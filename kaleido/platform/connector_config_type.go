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
	"fmt"
	"github.com/hashicorp/go-version"
	"net/http"
	"net/url"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type ConnectorConfigTypeResourceModel struct {
	ID             types.String `tfsdk:"id"`
	Environment    types.String `tfsdk:"environment"`
	Service        types.String `tfsdk:"service"`
	Name           types.String `tfsdk:"name"`
	Version        types.String `tfsdk:"version"`
	CurrentVersion types.String `tfsdk:"current_version"`
}

type ConnectorConfigTypeAPIModel struct {
	ID      string         `json:"id,omitempty"`
	Name    string         `json:"name,omitempty"`
	Version string         `json:"version,omitempty"`
	Schema  map[string]any `json:"schema,omitempty"`
}

var _ resource.ResourceWithModifyPlan = &connectorConfigTypeResource{}

func ConnectorConfigTypeResourceFactory() resource.Resource {
	return &connectorConfigTypeResource{}
}

type connectorConfigTypeResource struct {
	commonResource
}

func (r *connectorConfigTypeResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kaleido_platform_connector_config_type"
}

func (r *connectorConfigTypeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Deploys a config type from a connector service's embedded definitions, and upgrades it when `version` is raised.",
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
				Description:   "Name of the config type (e.g. evm.confirmations, btc.feeRate)",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"version": &schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Template version of the deployed config type. A config type only moves forward, and only to the newest template the " +
					"connector service stores, so the one value that can be set here besides the deployed version is that latest version - see the " +
					"kaleido_platform_connector_template_versions data source (type = \"config_type\"). Raising it upgrades the config type in place, " +
					"keeping its config profiles; the connector refuses the upgrade if an existing profile does not fit the new schema. " +
					"If omitted, the config type is deployed at the latest version and then held there. " +
					"Upgrade a config type before the connector flows that need its newer version.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"current_version": &schema.StringAttribute{
				Computed:    true,
				Description: "The version of the config type deployed on the connector service.",
			},
		},
	}
}

func (r *connectorConfigTypeResource) apiPath(data *ConnectorConfigTypeResourceModel, suffix string) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/metadata/config-types/%s%s",
		data.Environment.ValueString(), data.Service.ValueString(), url.PathEscape(data.Name.ValueString()), suffix)
}

// deployedPath is the config type as deployed on the connector service. The metadata route returns
// the latest template instead, whatever is deployed.
func (r *connectorConfigTypeResource) deployedPath(data *ConnectorConfigTypeResourceModel) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/config-types/%s",
		data.Environment.ValueString(), data.Service.ValueString(), url.PathEscape(data.Name.ValueString()))
}

func (r *connectorConfigTypeResource) toData(api *ConnectorConfigTypeAPIModel, data *ConnectorConfigTypeResourceModel) {
	if api.ID != "" {
		data.ID = types.StringValue(api.ID)
	} else if data.ID.IsNull() || data.ID.IsUnknown() {
		data.ID = types.StringValue(api.Name)
	}
	data.Version = optionalString(api.Version)
	data.CurrentVersion = types.StringValue(api.Version)
}

func (r *connectorConfigTypeResource) call(ctx context.Context, data *ConnectorConfigTypeResourceModel, suffix string, api *ConnectorConfigTypeAPIModel, diagnostics *diag.Diagnostics) bool {
	ok, _ := r.apiRequest(ctx, http.MethodPost, r.apiPath(data, suffix), map[string]any{}, api, diagnostics)
	return ok
}

// ModifyPlan refuses, at plan time, a `version` the connector service could not deliver: one below the
// deployed version, or one that is not the newest stored template. /upgrade takes no target version.
func (r *connectorConfigTypeResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan ConnectorConfigTypeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Version.IsNull() || plan.Version.IsUnknown() {
		return
	}
	if !req.State.Raw.IsNull() {
		var state ConnectorConfigTypeResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() || plan.Version.Equal(state.Version) {
			return
		}
		if !state.Version.IsNull() && !state.Version.IsUnknown() {
			planned, err1 := version.NewVersion(plan.Version.ValueString())
			deployed, err2 := version.NewVersion(state.Version.ValueString())
			if err1 == nil && err2 == nil && planned.LessThan(deployed) {
				resp.Diagnostics.AddAttributeError(path.Root("version"), "Config type version cannot be lowered",
					fmt.Sprintf("Config type %q is deployed at %q; %q is older. Config types only move forward.",
						plan.Name.ValueString(), state.Version.ValueString(), plan.Version.ValueString()))
				return
			}
		}
	}
	if plan.Environment.IsUnknown() || plan.Service.IsUnknown() || plan.Name.IsUnknown() {
		return // checked again at apply, once known
	}
	var versions []ConnectorTemplateVersionAPIModel
	if ok, _ := r.apiRequest(ctx, http.MethodGet, r.apiPath(&plan, "/versions"), nil, &versions, &resp.Diagnostics); !ok {
		return
	}
	latest := ""
	for _, v := range versions {
		if v.Latest {
			latest = v.Version
		}
	}
	if latest != "" && latest != plan.Version.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("version"), "Config type can only move to its latest version",
			fmt.Sprintf("Config type %q can only be deployed or upgraded to the newest template the connector service stores, %q - not %q. "+
				"Set version to %q (for example from the kaleido_platform_connector_template_versions data source's latest).",
				plan.Name.ValueString(), latest, plan.Version.ValueString(), latest))
	}
}

// checkConfigTypeVersion fails the apply when the config type did not end up at the requested version.
func checkConfigTypeVersion(requested types.String, api *ConnectorConfigTypeAPIModel, diagnostics *diag.Diagnostics) {
	if requested.IsNull() || requested.IsUnknown() || requested.ValueString() == api.Version {
		return
	}
	diagnostics.AddAttributeError(path.Root("version"), "Config type version mismatch",
		fmt.Sprintf("Requested version %q of config type %q, but the connector service has it at %q.",
			requested.ValueString(), api.Name, api.Version))
}

func (r *connectorConfigTypeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ConnectorConfigTypeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var api ConnectorConfigTypeAPIModel
	if !r.call(ctx, &data, "/deploy", &api, &resp.Diagnostics) {
		return
	}
	// /deploy leaves a config type that already exists as it is. When a version is asked for and the
	// existing one is behind it, move it forward.
	requested := data.Version
	if !requested.IsNull() && !requested.IsUnknown() && api.Version != requested.ValueString() {
		if !r.call(ctx, &data, "/upgrade", &api, &resp.Diagnostics) {
			return
		}
	}
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	checkConfigTypeVersion(requested, &api, &resp.Diagnostics)
}

func (r *connectorConfigTypeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ConnectorConfigTypeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var api ConnectorConfigTypeAPIModel
	ok, status := r.apiRequest(ctx, http.MethodGet, r.deployedPath(&data), nil, &api, &resp.Diagnostics, Allow404())
	if !ok {
		return
	}
	if status == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// Update is reached only when version is raised: every other attribute replaces the resource.
// /upgrade moves the config type to the latest template and never backwards.
func (r *connectorConfigTypeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ConnectorConfigTypeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &data.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var api ConnectorConfigTypeAPIModel
	if !r.call(ctx, &data, "/upgrade", &api, &resp.Diagnostics) {
		return
	}
	requested := data.Version
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	checkConfigTypeVersion(requested, &api, &resp.Diagnostics)
}

func (r *connectorConfigTypeResource) Delete(_ context.Context, _ resource.DeleteRequest, _ *resource.DeleteResponse) {
	// Config types are template-level resources bundled with the connector image.
	// The connector-manager does not currently expose a delete endpoint; removing this
	// resource from state is a no-op. See .ai/plan.md for the open verification item.
}
