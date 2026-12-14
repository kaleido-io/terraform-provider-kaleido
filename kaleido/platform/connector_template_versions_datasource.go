// Copyright © Kaleido, Inc. 2026

// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at

//     http://www.apache.org/licenses/LICENSE-2.0

// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// connectorTemplateTypePaths maps each type the data source accepts to its connector-manager
// metadata route segment.
var connectorTemplateTypePaths = map[string]string{
	"connector_flow":  "connector-flows",
	"standard_api":    "standard-apis",
	"config_type":     "config-types",
	"stream_factory":  "connector-stream-factories",
	"standard_stream": "standard-streams",
}

type ConnectorTemplateVersionsDatasourceModel struct {
	Environment types.String                    `tfsdk:"environment"`
	Service     types.String                    `tfsdk:"service"`
	Type        types.String                    `tfsdk:"type"`
	Name        types.String                    `tfsdk:"name"`
	Latest      types.String                    `tfsdk:"latest"`
	Versions    []ConnectorTemplateVersionModel `tfsdk:"versions"`
}

type ConnectorTemplateVersionModel struct {
	Version            types.String `tfsdk:"version"`
	Latest             types.Bool   `tfsdk:"latest"`
	Supported          types.Bool   `tfsdk:"supported"`
	VersionDescription types.String `tfsdk:"version_description"`
}

type ConnectorTemplateVersionAPIModel struct {
	Version            string `json:"version"`
	Latest             bool   `json:"latest"`
	Supported          bool   `json:"supported"`
	VersionDescription string `json:"versionDescription,omitempty"`
}

func ConnectorTemplateVersionsDatasourceModelFactory() datasource.DataSource {
	return &connectorTemplateVersionsDatasource{}
}

type connectorTemplateVersionsDatasource struct {
	commonDataSource
}

func (s *connectorTemplateVersionsDatasource) Metadata(_ context.Context, _ datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = "kaleido_platform_connector_template_versions"
}

func (s *connectorTemplateVersionsDatasource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The template versions a connector service stores for one connector flow, standard API, config type, stream factory or standard stream, newest first. " +
			"Set a connector flow's `version` to `latest` to have it upgrade whenever the connector offers a newer template - the upgrade " +
			"still appears in the plan, so it is always reviewable. A stream factory's `version` can be set to `latest` the same way - " +
			"it is the only version a stream factory can move to.",
		Attributes: map[string]schema.Attribute{
			"environment": &schema.StringAttribute{
				Required:    true,
				Description: "Environment ID",
			},
			"service": &schema.StringAttribute{
				Required:    true,
				Description: "Connector service ID",
			},
			"type": &schema.StringAttribute{
				Required:    true,
				Description: "What the template is: connector_flow, standard_api, config_type, stream_factory or standard_stream.",
				Validators:  []validator.String{stringvalidator.OneOf("connector_flow", "standard_api", "config_type", "stream_factory", "standard_stream")},
			},
			"name": &schema.StringAttribute{
				Required:    true,
				Description: "Template name - for a connector flow, standard API, stream factory or standard stream its name (e.g. submission, blockEvents), for a config type its full name (e.g. evm.gasPricing).",
			},
			"latest": &schema.StringAttribute{
				Computed: true,
				Description: "The newest version the connector service stores - the one deployed when a connector flow's version is omitted. " +
					"Null when the connector runtime does not version this type of template.",
			},
			"versions": &schema.ListNestedAttribute{
				Computed:    true,
				Description: "Every stored version, newest first. Empty when the connector runtime does not version this type of template.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"version": &schema.StringAttribute{
							Computed:    true,
							Description: "The version string.",
						},
						"latest": &schema.BoolAttribute{
							Computed:    true,
							Description: "True for the newest stored version.",
						},
						"supported": &schema.BoolAttribute{
							Computed: true,
							Description: "False when the version is below the protocol's minimum supported version: it can still be read, " +
								"but a connector flow cannot be deployed or upgraded to it.",
						},
						"version_description": &schema.StringAttribute{
							Computed:    true,
							Description: "What changed in this version, where the template describes it.",
						},
					},
				},
			},
		},
	}
}

func (s *connectorTemplateVersionsDatasource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data ConnectorTemplateVersionsDatasourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	p := fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/metadata/%s/%s/versions",
		data.Environment.ValueString(), data.Service.ValueString(),
		connectorTemplateTypePaths[data.Type.ValueString()], data.Name.ValueString())
	var api []ConnectorTemplateVersionAPIModel
	ok, status := s.apiRequest(ctx, http.MethodGet, p, nil, &api, &resp.Diagnostics, Allow404())
	if !ok {
		return
	}
	if status == http.StatusNotFound && !s.templateExists(ctx, &data, &resp.Diagnostics) {
		return
	}

	data.Latest = types.StringNull()
	data.Versions = make([]ConnectorTemplateVersionModel, 0, len(api))
	for _, v := range api {
		data.Versions = append(data.Versions, ConnectorTemplateVersionModel{
			Version:            types.StringValue(v.Version),
			Latest:             types.BoolValue(v.Latest),
			Supported:          types.BoolValue(v.Supported),
			VersionDescription: optionalString(v.VersionDescription),
		})
		if v.Latest {
			data.Latest = types.StringValue(v.Version)
		}
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, data)...)
}

// templateExists tells a connector runtime that does not version this type of template - its
// /versions route is missing, but the template is there - from a template that does not exist. The
// first reads as no versions, so configuration can read versions without first knowing which
// runtime it runs against; the second is an error.
func (s *connectorTemplateVersionsDatasource) templateExists(ctx context.Context, data *ConnectorTemplateVersionsDatasourceModel, diagnostics *diag.Diagnostics) bool {
	p := fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/metadata/%s/%s",
		data.Environment.ValueString(), data.Service.ValueString(),
		connectorTemplateTypePaths[data.Type.ValueString()], data.Name.ValueString())
	var template json.RawMessage
	ok, status := s.apiRequest(ctx, http.MethodGet, p, nil, &template, diagnostics, Allow404())
	if !ok {
		return false
	}
	if status == http.StatusNotFound {
		diagnostics.AddError("Connector template not found",
			fmt.Sprintf("The connector service has no %s template named %q.", data.Type.ValueString(), data.Name.ValueString()))
		return false
	}
	return true
}
