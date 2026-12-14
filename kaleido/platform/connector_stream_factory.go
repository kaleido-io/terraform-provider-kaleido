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
	"net/http"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type ConnectorStreamFactoryResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Environment types.String `tfsdk:"environment"`
	Service     types.String `tfsdk:"service"`
	Name        types.String `tfsdk:"name"`
	ConfigType  types.String `tfsdk:"config_type"`
	Version     types.String `tfsdk:"version"`
}

// ConnectorStreamFactoryAPIModel is the engine's StreamFactory as the connector service returns it.
// version is absent on a connector runtime that predates versioned stream factories, and on a
// factory deployed before versions were recorded.
type ConnectorStreamFactoryAPIModel struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	ConfigType string `json:"configType,omitempty"`
	Version    string `json:"version,omitempty"`
}

func ConnectorStreamFactoryResourceFactory() resource.Resource {
	return &connectorStreamFactoryResource{}
}

type connectorStreamFactoryResource struct {
	commonResource
}

var _ resource.ResourceWithModifyPlan = &connectorStreamFactoryResource{}

func (r *connectorStreamFactoryResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kaleido_platform_connector_stream_factory"
}

func (r *connectorStreamFactoryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Deploys a connector stream factory from a connector service's embedded definitions. Stream factories are referenced by standard streams and by user-managed streams that share the same event source.",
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
				Description:   "Stream factory template name (e.g. blockEvents, transactionEvents)",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"config_type": &schema.StringAttribute{
				Computed:    true,
				Description: "The config type this factory expects on its streams, as reported by the connector.",
			},
			"version": &schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Template version of the deployed stream factory. A stream factory only moves forward, and only to the newest " +
					"template the connector service stores, so the one value that can be set here besides the deployed version is that latest " +
					"version - see the kaleido_platform_connector_template_versions data source (type = \"stream_factory\"). Raising it upgrades the " +
					"factory in place; streams already built from it keep working, and are rebuilt on the new version when their " +
					"stream_factory_version is raised to match. If omitted, the factory is deployed at the latest version and then held there. " +
					"Null when the connector service does not record stream factory versions.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *connectorStreamFactoryResource) metadataPath(data *ConnectorStreamFactoryResourceModel, suffix string) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/metadata/connector-stream-factories/%s%s",
		data.Environment.ValueString(), data.Service.ValueString(), data.Name.ValueString(), suffix)
}

func (r *connectorStreamFactoryResource) instancePath(data *ConnectorStreamFactoryResourceModel) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/stream-factories/%s",
		data.Environment.ValueString(), data.Service.ValueString(), data.Name.ValueString())
}

func (r *connectorStreamFactoryResource) toData(api *ConnectorStreamFactoryAPIModel, data *ConnectorStreamFactoryResourceModel) {
	if api.ID != "" {
		data.ID = types.StringValue(api.ID)
	} else if data.ID.IsNull() || data.ID.IsUnknown() {
		data.ID = types.StringValue(api.Name)
	}
	data.ConfigType = types.StringValue(api.ConfigType)
	data.Version = optionalString(api.Version)
}

// ModifyPlan refuses, at plan time, a `version` the connector service could not deliver: one below
// the deployed version, or one that is not the newest stored template. /upgrade takes no target
// version - it always moves to the latest template - so without this check a stale pin would only
// fail after the upgrade had already happened.
func (r *connectorStreamFactoryResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan ConnectorStreamFactoryResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.Version.IsNull() || plan.Version.IsUnknown() {
		return
	}
	if !req.State.Raw.IsNull() {
		var state ConnectorStreamFactoryResourceModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() || plan.Version.Equal(state.Version) {
			return // nothing to move
		}
		if refuseLowerStreamFactoryVersion(&plan, &state, &resp.Diagnostics) {
			return
		}
	}
	if plan.Environment.IsUnknown() || plan.Service.IsUnknown() || plan.Name.IsUnknown() {
		return // checked again at apply, once known
	}
	r.requireLatestVersion(ctx, &plan, &resp.Diagnostics)
}

// refuseLowerStreamFactoryVersion reports a planned version older than the deployed one. A deployed
// factory with no recorded version predates versioning, so any version is forward from it.
func refuseLowerStreamFactoryVersion(plan, state *ConnectorStreamFactoryResourceModel, diagnostics *diag.Diagnostics) bool {
	if state.Version.IsNull() || state.Version.IsUnknown() {
		return false
	}
	planned, err1 := version.NewVersion(plan.Version.ValueString())
	deployed, err2 := version.NewVersion(state.Version.ValueString())
	if err1 != nil || err2 != nil || !planned.LessThan(deployed) {
		return false
	}
	diagnostics.AddAttributeError(path.Root("version"), "Stream factory version cannot be lowered",
		fmt.Sprintf("Stream factory %q is deployed at %q; %q is older. Stream factories only move forward.",
			plan.Name.ValueString(), state.Version.ValueString(), plan.Version.ValueString()))
	return true
}

// requireLatestVersion checks the planned version is the newest template the connector service
// stores - the only version /deploy and /upgrade can produce.
func (r *connectorStreamFactoryResource) requireLatestVersion(ctx context.Context, plan *ConnectorStreamFactoryResourceModel, diagnostics *diag.Diagnostics) {
	var versions []ConnectorTemplateVersionAPIModel
	ok, status := r.apiRequest(ctx, http.MethodGet, r.metadataPath(plan, "/versions"), nil, &versions, diagnostics, Allow404())
	if !ok {
		return
	}
	if status == http.StatusNotFound {
		diagnostics.AddAttributeError(path.Root("version"), "Connector runtime does not version stream factories",
			fmt.Sprintf("version is set on stream factory %q, but its connector runtime predates versioned stream factories. "+
				"Upgrade the connector runtime, or remove version.", plan.Name.ValueString()))
		return
	}
	latest := ""
	for _, v := range versions {
		if v.Latest {
			latest = v.Version
		}
	}
	if latest == "" || latest == plan.Version.ValueString() {
		return // an unversioned template has no latest to compare with: let the service decide
	}
	diagnostics.AddAttributeError(path.Root("version"), "Stream factory can only move to its latest version",
		fmt.Sprintf("Stream factory %q can only be deployed or upgraded to the newest template the connector service stores, %q - not %q. "+
			"Set version to %q (for example from the kaleido_platform_connector_template_versions data source's latest).",
			plan.Name.ValueString(), latest, plan.Version.ValueString(), latest))
}

// checkStreamFactoryVersion fails the apply when the factory did not end up at the requested
// version - for example a newer template was stored between plan and apply.
func checkStreamFactoryVersion(requested types.String, api *ConnectorStreamFactoryAPIModel, diagnostics *diag.Diagnostics) {
	if requested.IsNull() || requested.IsUnknown() || requested.ValueString() == api.Version {
		return
	}
	diagnostics.AddAttributeError(path.Root("version"), "Stream factory version mismatch",
		fmt.Sprintf("Requested version %q of stream factory %q, but the connector service has it at %q.",
			requested.ValueString(), api.Name, api.Version))
}

func (r *connectorStreamFactoryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ConnectorStreamFactoryResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var api ConnectorStreamFactoryAPIModel
	ok, _ := r.apiRequest(ctx, http.MethodPost, r.metadataPath(&data, "/deploy"), map[string]any{}, &api, &resp.Diagnostics)
	if !ok {
		return
	}
	// /deploy leaves a factory that already exists as it is. When a version is asked for and the
	// existing factory is behind it, move it forward.
	requested := data.Version
	if !requested.IsNull() && !requested.IsUnknown() && api.Version != requested.ValueString() {
		if ok, _ := r.apiRequest(ctx, http.MethodPost, r.metadataPath(&data, "/upgrade"), map[string]any{}, &api, &resp.Diagnostics); !ok {
			return
		}
	}
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	checkStreamFactoryVersion(requested, &api, &resp.Diagnostics)
}

func (r *connectorStreamFactoryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ConnectorStreamFactoryResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	var api ConnectorStreamFactoryAPIModel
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

func (r *connectorStreamFactoryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ConnectorStreamFactoryResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &data.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	// version is the only attribute that updates in place, so reaching here means it was raised (or
	// is unknown until apply). /upgrade moves the factory to the latest template and never backwards.
	var api ConnectorStreamFactoryAPIModel
	ok, _ := r.apiRequest(ctx, http.MethodPost, r.metadataPath(&data, "/upgrade"), map[string]any{}, &api, &resp.Diagnostics)
	if !ok {
		return
	}
	requested := data.Version
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	checkStreamFactoryVersion(requested, &api, &resp.Diagnostics)
}

func (r *connectorStreamFactoryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ConnectorStreamFactoryResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.apiRequest(ctx, http.MethodDelete, r.instancePath(&data), nil, nil, &resp.Diagnostics, Allow404())
}
