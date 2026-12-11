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
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"gopkg.in/yaml.v3"
)

type WFEWorkflowResourceModel struct {
	ID                        types.String `tfsdk:"id"`
	Name                      types.String `tfsdk:"name"`
	Description               types.String `tfsdk:"description"`
	Environment               types.String `tfsdk:"environment"`
	Service                   types.String `tfsdk:"service"`
	FlowYAML                  types.String `tfsdk:"flow_yaml"` // yaml string containing workflow definition
	AppliedVersion            types.String `tfsdk:"applied_version"`
	Created                   types.String `tfsdk:"created"`
	Updated                   types.String `tfsdk:"updated"`
	HandlerBindingsJSON       types.String `tfsdk:"handler_bindings_json"`
	SubflowBindingsJSON       types.String `tfsdk:"subflow_bindings_json"`
	ConfigProfileBindingsJSON types.String `tfsdk:"config_profile_bindings_json"`
	Labels                    types.Map    `tfsdk:"labels"`
}

type WFEWorkflowAPIModel struct {
	ID                    string                 `json:"id,omitempty"`
	Name                  string                 `json:"name,omitempty"`
	Description           string                 `json:"description,omitempty"`
	Created               *time.Time             `json:"created,omitempty"`
	Updated               *time.Time             `json:"updated,omitempty"`
	CurrentVersion        string                 `json:"currentVersion,omitempty"`
	HandlerBindings       map[string]interface{} `json:"handlerBindings,omitempty"`
	SubflowBindings       map[string]interface{} `json:"subflowBindings,omitempty"`
	ConfigProfileBindings map[string]interface{} `json:"configProfileBindings,omitempty"`
	Labels                map[string]string      `json:"labels,omitempty"`
}

type Definition map[string]interface{}

type WFEWorkflowVersionAPIModel struct {
	Definition
	ID          string     `json:"id,omitempty"`
	Name        string     `json:"name,omitempty"`
	WorkflowID  string     `json:"workflowId,omitempty"`
	Description string     `json:"description,omitempty"`
	Hash        string     `json:"hash,omitempty"`
	Created     *time.Time `json:"created,omitempty"`
	Updated     *time.Time `json:"updated,omitempty"`
}

func WFEWorkflowResourceFactory() resource.Resource {
	return &wfe_workflowResource{}
}

type wfe_workflowResource struct {
	commonResource
}

func (r *wfe_workflowResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kaleido_platform_wfe_workflow"
}

func (r *wfe_workflowResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The Workflow Engine Workflow resource allows you to manage workflows in the Workflow Engine.",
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
				Description:   "Workflow Engine service ID",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": &schema.StringAttribute{
				Required:      true,
				Description:   "The name of the workflow",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"description": &schema.StringAttribute{
				Optional:    true,
				Description: "Description of the workflow",
			},
			"flow_yaml": &schema.StringAttribute{
				Required:    true,
				Description: "The workflow definition as YAML.  This includes stages, events, operations and subflows but does not include handler bindings or subflow bindings",
			},
			"applied_version": &schema.StringAttribute{
				Computed:    true,
				Description: "The currently applied version of the workflow",
			},
			"created": &schema.StringAttribute{
				Computed:    true,
				Description: "Creation timestamp",
			},
			"updated": &schema.StringAttribute{
				Computed:    true,
				Description: "Last update timestamp",
			},
			"handler_bindings_json": &schema.StringAttribute{
				Optional:    true,
				Description: "The workflow handler bindings as JSON",
			},
			"subflow_bindings_json": &schema.StringAttribute{
				Optional:    true,
				Description: "The workflow subflow bindings as JSON",
			},
			"config_profile_bindings_json": &schema.StringAttribute{
				Optional:    true,
				Description: "The workflow config profile bindings as JSON",
			},
			"labels": &schema.MapAttribute{
				Optional:    true,
				ElementType: types.StringType,
				Description: "The workflow's labels, which access to the workflow and to its transactions can be granted on. When set, they are the workflow's whole set of labels: a label added outside Terraform is removed on the next apply. When not set, the workflow's labels are left as they are. Removing this argument does not remove the labels, because the Workflow Engine cannot clear a workflow's labels",
				Validators:  []validator.Map{mapvalidator.SizeAtLeast(1)},
			},
		},
	}
}

func (r *wfe_workflowResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.commonResource.Configure(ctx, req, resp)
}

func (r *wfe_workflowResource) apiGetPath(data *WFEWorkflowResourceModel, idOrName string) string {
	return r.apiPath(data, idOrName) + "?withActive=true"
}

func (r *wfe_workflowResource) apiPath(data *WFEWorkflowResourceModel, idOrName string) string {
	env := data.Environment.ValueString()
	service := data.Service.ValueString()
	// idOrName may be a workflow name that contains "/" (e.g. connector-owned flows
	// named "<connectorServiceId>/connector-flows/<flow>"). Escape it so the slashes
	// are not routed as extra path segments. The API canonicalizes it back to the
	// unescaped name, so state stays consistent with configuration.
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/workflows/%s", env, service, url.PathEscape(idOrName))
}

func (r *wfe_workflowResource) apiWorkflowVersionPath(data *WFEWorkflowResourceModel, idOrName string) string {
	env := data.Environment.ValueString()
	service := data.Service.ValueString()
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/workflows/%s/versions", env, service, url.PathEscape(idOrName))
}

func (r *wfe_workflowResource) toAPI(ctx context.Context, data *WFEWorkflowResourceModel, api *WFEWorkflowAPIModel, diagnostics *diag.Diagnostics) {
	api.Name = data.Name.ValueString()
	api.Description = data.Description.ValueString()

	if !data.Labels.IsNull() {
		labels := make(map[string]string)
		diagnostics.Append(data.Labels.ElementsAs(ctx, &labels, false)...)
		api.Labels = labels
	}

	if !data.HandlerBindingsJSON.IsNull() && data.HandlerBindingsJSON.ValueString() != "" {
		handlerBindings := make(map[string]interface{})
		if err := json.Unmarshal([]byte(data.HandlerBindingsJSON.ValueString()), &handlerBindings); err != nil {
			diagnostics.AddError("Invalid JSON", fmt.Sprintf("Failed to parse workflow handler bindings JSON: %v.  %s", err, data.HandlerBindingsJSON.ValueString()))
			return
		}
		api.HandlerBindings = handlerBindings
	}

	if !data.SubflowBindingsJSON.IsNull() && data.SubflowBindingsJSON.ValueString() != "" {
		subflowBindings := make(map[string]interface{})
		if err := json.Unmarshal([]byte(data.SubflowBindingsJSON.ValueString()), &subflowBindings); err != nil {
			diagnostics.AddError("Invalid JSON", fmt.Sprintf("Failed to parse workflow subflow bindings JSON: %v.  %s", err, data.SubflowBindingsJSON.ValueString()))
			return
		}
		api.SubflowBindings = subflowBindings
	}

	if !data.ConfigProfileBindingsJSON.IsNull() && data.ConfigProfileBindingsJSON.ValueString() != "" {
		configProfileBindings := make(map[string]interface{})
		if err := json.Unmarshal([]byte(data.ConfigProfileBindingsJSON.ValueString()), &configProfileBindings); err != nil {
			diagnostics.AddError("Invalid JSON", fmt.Sprintf("Failed to parse workflow config profile bindings JSON: %v.  %s", err, data.ConfigProfileBindingsJSON.ValueString()))
			return
		}
		api.ConfigProfileBindings = configProfileBindings
	}
}

func (r *wfe_workflowResource) toData(ctx context.Context, api *WFEWorkflowAPIModel, data *WFEWorkflowResourceModel, diagnostics *diag.Diagnostics) {
	data.ID = types.StringValue(api.ID)
	data.Name = types.StringValue(api.Name)
	data.AppliedVersion = types.StringValue(api.CurrentVersion)

	// Labels are read back only when the configuration sets them. A workflow
	// whose labels are not managed here keeps whatever labels it has.
	if !data.Labels.IsNull() {
		labels := api.Labels
		if labels == nil {
			labels = map[string]string{}
		}
		labelsMap, d := types.MapValueFrom(ctx, types.StringType, labels)
		diagnostics.Append(d...)
		data.Labels = labelsMap
	}

	// Note: environment and service are not returned by the API, they remain as set in the resource

	if api.Description == "" {
		data.Description = types.StringNull()
	} else {
		data.Description = types.StringValue(api.Description)
	}

	if api.Created == nil {
		data.Created = types.StringNull()
	} else {
		data.Created = types.StringValue(api.Created.Format(time.RFC3339))
	}
	if api.Updated == nil {
		data.Updated = types.StringNull()
	} else {
		data.Updated = types.StringValue(api.Updated.Format(time.RFC3339))
	}
}

func (r *wfe_workflowResource) toVersionAPI(data *WFEWorkflowResourceModel, versionAPI *WFEWorkflowVersionAPIModel, diagnostics *diag.Diagnostics) bool {
	// Parse the definition YAML string
	var definition map[string]interface{}
	if err := yaml.Unmarshal([]byte(data.FlowYAML.ValueString()), &definition); err != nil {
		diagnostics.AddError("Invalid YAML", fmt.Sprintf("Failed to parse workflow definition YAML: %v", err))
		return false
	}

	versionAPI.Definition = definition
	versionAPI.Description = data.Description.ValueString()

	return true
}

func (r *wfe_workflowResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {

	var data WFEWorkflowResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var api WFEWorkflowAPIModel
	r.toAPI(ctx, &data, &api, &resp.Diagnostics)

	// Create the workflow
	ok, _ := r.apiRequest(ctx, http.MethodPut, r.apiPath(&data, api.Name), &api, &api, &resp.Diagnostics)
	if !ok {
		return
	}

	// Create the initial version with definition
	var versionAPI WFEWorkflowVersionAPIModel
	ok = r.toVersionAPI(&data, &versionAPI, &resp.Diagnostics)
	if !ok {
		return
	}

	ok, _ = r.apiRequest(ctx, http.MethodPost, r.apiWorkflowVersionPath(&data, api.Name), data.FlowYAML.ValueString(), nil, &resp.Diagnostics, YAMLBody())
	if !ok {
		return
	}

	// Fetch the updated workflow with the current version
	var updatedAPI WFEWorkflowAPIModel
	getPath := r.apiGetPath(&data, api.Name)
	ok, _ = r.apiRequest(ctx, http.MethodGet, getPath, nil, &updatedAPI, &resp.Diagnostics)
	if !ok {
		return
	}

	r.toData(ctx, &updatedAPI, &data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *wfe_workflowResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data WFEWorkflowResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var api WFEWorkflowAPIModel
	ok, status := r.apiRequest(ctx, http.MethodGet, r.apiPath(&data, data.ID.ValueString()), nil, &api, &resp.Diagnostics, Allow404())
	if !ok {
		return
	}
	if status == 404 {
		resp.State.RemoveResource(ctx)
		return
	}

	r.toData(ctx, &api, &data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *wfe_workflowResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data WFEWorkflowResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &data.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var stateLabels types.Map
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("labels"), &stateLabels)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var api WFEWorkflowAPIModel
	r.toAPI(ctx, &data, &api, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	workflowID := data.ID.ValueString()

	// Update the workflow metadata. A PATCH adds the labels it is given to the
	// workflow's labels, so a label removed from the configuration would stay.
	// A PUT replaces them, so a workflow with labels is updated with a PUT.
	updateMethod := http.MethodPatch
	if !data.Labels.IsNull() {
		updateMethod = http.MethodPut
	}
	if data.Labels.IsNull() && !stateLabels.IsNull() {
		resp.Diagnostics.AddWarning(
			"Workflow labels are no longer managed",
			fmt.Sprintf("The labels argument was removed from workflow '%s'. The workflow keeps the labels it has: the Workflow Engine cannot clear a workflow's labels.", api.Name),
		)
	}
	ok, _ := r.apiRequest(ctx, updateMethod, r.apiPath(&data, workflowID), &api, &api, &resp.Diagnostics)
	if !ok {
		return
	}

	// Create a new version with updated definition
	var versionAPI WFEWorkflowVersionAPIModel
	ok = r.toVersionAPI(&data, &versionAPI, &resp.Diagnostics)
	if !ok {
		return
	}

	ok, _ = r.apiRequest(ctx, http.MethodPost, r.apiWorkflowVersionPath(&data, api.Name), data.FlowYAML.ValueString(), nil, &resp.Diagnostics, YAMLBody())
	if !ok {
		return
	}

	// Fetch the updated workflow with the current version
	var updatedAPI WFEWorkflowAPIModel
	getPath := r.apiGetPath(&data, workflowID)
	ok, _ = r.apiRequest(ctx, http.MethodGet, getPath, nil, &updatedAPI, &resp.Diagnostics)
	if !ok {
		return
	}

	r.toData(ctx, &updatedAPI, &data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *wfe_workflowResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data WFEWorkflowResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, _ = r.apiRequest(ctx, http.MethodDelete, r.apiPath(&data, data.ID.ValueString()), nil, nil, &resp.Diagnostics, Allow404())
	r.waitForRemoval(ctx, r.apiPath(&data, data.ID.ValueString()), &resp.Diagnostics)
}
