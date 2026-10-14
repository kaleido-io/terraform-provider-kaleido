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
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type ConnectorStandardStreamResourceModel struct {
	ID                    types.String `tfsdk:"id"`
	Environment           types.String `tfsdk:"environment"`
	Service               types.String `tfsdk:"service"`
	Name                  types.String `tfsdk:"name"`
	Description           types.String `tfsdk:"description"`
	ConfigProfileNameOrID types.String `tfsdk:"config_profile_name_or_id"`
}

type ConnectorStandardStreamDeployAPIModel struct {
	Name                  string `json:"name,omitempty"`
	Description           string `json:"description,omitempty"`
	ConfigProfileNameOrID string `json:"configProfileNameOrId,omitempty"`
}

// ConnectorStandardStreamAPIModel is the part of the engine's Stream this resource reads.
type ConnectorStandardStreamAPIModel struct {
	ID              string `json:"id,omitempty"`
	Name            string `json:"name,omitempty"`
	StreamFactoryID string `json:"streamFactoryId,omitempty"`
}

// connectorFactoryStreamAPIModel is a stream as the stream factory's own API returns it, and - with
// the read-only fields left empty - the StreamFactoryStreamCreationInput that rebuilds it. Every
// field is passed through as raw JSON, so a rebuild sends back exactly what the engine holds and
// this provider never has to model the event source or processor.
type connectorFactoryStreamAPIModel struct {
	Name           string          `json:"name"`
	Description    *string         `json:"description,omitempty"`
	Started        *bool           `json:"started,omitempty"`
	Transform      json.RawMessage `json:"transform,omitempty"`
	EventSource    json.RawMessage `json:"eventSource,omitempty"`
	EventProcessor json.RawMessage `json:"eventProcessor,omitempty"`
	Parameters     json.RawMessage `json:"parameters,omitempty"`
}

func ConnectorStandardStreamResourceFactory() resource.Resource {
	return &connectorStandardStreamResource{}
}

type connectorStandardStreamResource struct {
	commonResource
}

func (r *connectorStandardStreamResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kaleido_platform_connector_standard_stream"
}

func (r *connectorStandardStreamResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Deploys a standard stream from a connector service's embedded definitions, optionally binding it to a config profile.",
		Attributes: map[string]schema.Attribute{
			"id": &schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"environment": &schema.StringAttribute{
				Required:      true,
				Description:   "Environment ID",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"service": &schema.StringAttribute{
				Required:      true,
				Description:   "Connector service ID",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": &schema.StringAttribute{
				Required:      true,
				Description:   "Standard stream template name (e.g. newBlocks)",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"description": &schema.StringAttribute{
				Optional:    true,
				Description: "Optional description override.",
			},
			"config_profile_name_or_id": &schema.StringAttribute{
				Optional: true,
				Description: "Name or ID of the config profile to bind to the stream (must be of the config type expected by the stream's factory). " +
					"Changing it rebuilds the stream with the new profile's value; removing it leaves the stream's current config in place.",
			},
		},
	}
}

func (r *connectorStandardStreamResource) metadataPath(data *ConnectorStandardStreamResourceModel, suffix string) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/metadata/standard-streams/%s%s",
		data.Environment.ValueString(), data.Service.ValueString(), data.Name.ValueString(), suffix)
}

func (r *connectorStandardStreamResource) instancePath(data *ConnectorStandardStreamResourceModel) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/streams/%s",
		data.Environment.ValueString(), data.Service.ValueString(), data.Name.ValueString())
}

func (r *connectorStandardStreamResource) deployBody(data *ConnectorStandardStreamResourceModel) *ConnectorStandardStreamDeployAPIModel {
	body := &ConnectorStandardStreamDeployAPIModel{Name: data.Name.ValueString()}
	if !data.Description.IsNull() {
		body.Description = data.Description.ValueString()
	}
	if !data.ConfigProfileNameOrID.IsNull() {
		body.ConfigProfileNameOrID = data.ConfigProfileNameOrID.ValueString()
	}
	return body
}

// factoryStreamPath is the stream factory's own route for one of its streams. Only a PUT here
// rebuilds a stream from its factory and records the factory version it was built from.
func (r *connectorStandardStreamResource) factoryStreamPath(data *ConnectorStandardStreamResourceModel, factoryID string) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/stream-factories/%s/api/streams/%s",
		data.Environment.ValueString(), data.Service.ValueString(), url.PathEscape(factoryID), url.PathEscape(data.Name.ValueString()))
}

func (r *connectorStandardStreamResource) toData(api *ConnectorStandardStreamAPIModel, data *ConnectorStandardStreamResourceModel) {
	if api.ID != "" {
		data.ID = types.StringValue(api.ID)
	} else if data.ID.IsNull() || data.ID.IsUnknown() {
		data.ID = types.StringValue(api.Name)
	}
}

func (r *connectorStandardStreamResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ConnectorStandardStreamResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var api ConnectorStandardStreamAPIModel
	ok, _ := r.apiRequest(ctx, http.MethodPost, r.metadataPath(&data, "/deploy"), r.deployBody(&data), &api, &resp.Diagnostics)
	if !ok {
		return
	}
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *connectorStandardStreamResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ConnectorStandardStreamResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var api ConnectorStandardStreamAPIModel
	ok, status := r.apiRequest(ctx, http.MethodGet, r.instancePath(&data), nil, &api, &resp.Diagnostics, Allow404())
	if !ok {
		return
	}
	if status == 404 {
		resp.State.RemoveResource(ctx)
		return
	}
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Update re-applies the stream in place through its stream factory, with any change to the
// description or config profile applied. The stream keeps its ID and its position in the
// event source. /deploy cannot be used here: it only creates streams, and refuses one that exists.
func (r *connectorStandardStreamResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data, state ConnectorStandardStreamResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.ID = state.ID

	var current ConnectorStandardStreamAPIModel
	if ok, _ := r.apiRequest(ctx, http.MethodGet, r.instancePath(&data), nil, &current, &resp.Diagnostics); !ok {
		return
	}
	factoryID := current.StreamFactoryID
	if factoryID == "" {
		resp.Diagnostics.AddError("Stream has no stream factory",
			fmt.Sprintf("Stream %q was not built from a stream factory, so it cannot be rebuilt. Replace it instead (terraform apply -replace).", data.Name.ValueString()))
		return
	}

	var stream connectorFactoryStreamAPIModel
	if ok, _ := r.apiRequest(ctx, http.MethodGet, r.factoryStreamPath(&data, factoryID), nil, &stream, &resp.Diagnostics); !ok {
		return
	}
	if !data.Description.IsNull() && !data.Description.IsUnknown() {
		d := data.Description.ValueString()
		stream.Description = &d
	}
	if !data.ConfigProfileNameOrID.IsNull() && !data.ConfigProfileNameOrID.Equal(state.ConfigProfileNameOrID) {
		if !r.applyConfigProfile(ctx, &data, &stream, &resp.Diagnostics) {
			return
		}
	} else if len(stream.Parameters) > 0 && string(stream.Parameters) != "null" {
		// A stream built through the factory's config mapping is rebuilt from its parameters; the
		// engine refuses config alongside them.
		stream.EventSource = withoutHandlerConfig(stream.EventSource, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	var api ConnectorStandardStreamAPIModel
	if ok, _ := r.apiRequest(ctx, http.MethodPut, r.factoryStreamPath(&data, factoryID), &stream, &api, &resp.Diagnostics); !ok {
		return
	}
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// applyConfigProfile sets the stream's handler config to the named config profile's value, as
// /deploy does for a new stream, and drops any factory parameters the config replaces.
func (r *connectorStandardStreamResource) applyConfigProfile(ctx context.Context, data *ConnectorStandardStreamResourceModel, stream *connectorFactoryStreamAPIModel, diagnostics *diag.Diagnostics) bool {
	var profile ConnectorConfigProfileAPIModel
	p := fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/config-profiles/%s",
		data.Environment.ValueString(), data.Service.ValueString(), url.PathEscape(data.ConfigProfileNameOrID.ValueString()))
	if ok, _ := r.apiRequest(ctx, http.MethodGet, p, nil, &profile, diagnostics); !ok {
		return false
	}
	var es map[string]any
	if len(stream.EventSource) > 0 {
		if err := json.Unmarshal(stream.EventSource, &es); err != nil {
			diagnostics.AddError("Unexpected stream event source", err.Error())
			return false
		}
	}
	if es == nil {
		es = map[string]any{}
	}
	es["type"] = "handler"
	handler, _ := es["handler"].(map[string]any)
	if handler == nil {
		handler = map[string]any{}
	}
	handler["config"] = profile.Value
	es["handler"] = handler
	b, err := json.Marshal(es)
	if err != nil {
		diagnostics.AddError("Unexpected stream event source", err.Error())
		return false
	}
	stream.EventSource = b
	stream.Parameters = nil
	return true
}

// withoutHandlerConfig returns the event source with its handler config removed.
func withoutHandlerConfig(raw json.RawMessage, diagnostics *diag.Diagnostics) json.RawMessage {
	var es map[string]any
	if err := json.Unmarshal(raw, &es); err != nil {
		diagnostics.AddError("Unexpected stream event source", err.Error())
		return raw
	}
	if handler, ok := es["handler"].(map[string]any); ok {
		delete(handler, "config")
	}
	b, _ := json.Marshal(es)
	return b
}

func (r *connectorStandardStreamResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ConnectorStandardStreamResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apiRequest(ctx, http.MethodDelete, r.instancePath(&data), nil, nil, &resp.Diagnostics, Allow404())
}
