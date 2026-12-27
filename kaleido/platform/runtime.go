// Copyright © Kaleido, Inc. 2024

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
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type RuntimeResourceModel struct {
	ID                  types.String `tfsdk:"id"`
	Environment         types.String `tfsdk:"environment"`
	Type                types.String `tfsdk:"type"`
	Name                types.String `tfsdk:"name"`
	StackID             types.String `tfsdk:"stack_id"`
	ConfigJSON          types.String `tfsdk:"config_json"`
	LogLevel            types.String `tfsdk:"log_level"`
	Size                types.String `tfsdk:"size"`
	Replicas            types.Int64  `tfsdk:"replicas"`
	EnvironmentMemberID types.String `tfsdk:"environment_member_id"`
	Stopped             types.Bool   `tfsdk:"stopped"`
	Zone                types.String `tfsdk:"zone"`
	SubZone             types.String `tfsdk:"sub_zone"`
	StorageSize         types.Int64  `tfsdk:"storage_size"`
	StorageType         types.String `tfsdk:"storage_type"`
	ForceDelete         types.Bool   `tfsdk:"force_delete"`
	DNSRegistrations    types.List   `tfsdk:"dns_registrations"`
}

type RuntimeAPIModel struct {
	ID                  string                 `json:"id,omitempty"`
	Created             *time.Time             `json:"created,omitempty"`
	Updated             *time.Time             `json:"updated,omitempty"`
	Type                string                 `json:"type"`
	Name                string                 `json:"name"`
	StackID             string                 `json:"stackId,omitempty"`
	Config              map[string]interface{} `json:"config"`
	LogLevel            string                 `json:"loglevel,omitempty"`
	Size                string                 `json:"size,omitempty"`
	Replicas            *int64                 `json:"replicas,omitempty"`
	EnvironmentMemberID string                 `json:"environmentMemberId,omitempty"`
	Status              string                 `json:"status,omitempty"`
	Deleted             bool                   `json:"deleted,omitempty"`
	Stopped             bool                   `json:"stopped"`
	Zone                string                 `json:"zone,omitempty"`
	SubZone             string                 `json:"subZone,omitempty"`
	StorageSize         int64                  `json:"storageSize,omitempty"`
	StorageType         string                 `json:"storageType,omitempty"`
	DNSRegistrations    []string               `json:"dnsRegistrations,omitempty"`
}

func RuntimeResourceFactory() resource.Resource {
	return &runtimeResource{}
}

type runtimeResource struct {
	commonResource
}

func (r *runtimeResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kaleido_platform_runtime"
}

func (r *runtimeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Runtimes are the highly-available workloads that run the function of the services. They allow for controlling the compute, networking, storage, and scalability underlying the service(s).",
		Attributes: map[string]schema.Attribute{
			"id": &schema.StringAttribute{
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"type": &schema.StringAttribute{
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Description:   "Runtime type",
			},
			"name": &schema.StringAttribute{
				Required:    true,
				Description: "Runtime display name",
			},
			"stack_id": &schema.StringAttribute{
				Optional:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"environment": &schema.StringAttribute{
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Description:   "Environment ID",
			},
			"environment_member_id": &schema.StringAttribute{
				Computed: true,
			},
			"config_json": &schema.StringAttribute{
				Required: true,
			},
			"log_level": &schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Log Level setting. Updating this field will prompt a runtime restart when applied. ERROR, DEBUG, TRACE",
			},
			"size": &schema.StringAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Specification for the runtime's size.",
			},
			"replicas": &schema.Int64Attribute{
				Optional:    true,
				Validators:  []validator.Int64{int64validator.AtLeast(1)},
				Description: "Number of replicas. Left unchanged if not set.",
			},
			"stopped": &schema.BoolAttribute{
				Optional:    true,
				Computed:    true,
				Description: "Stops your runtime as long as this value is set to `true`",
			},
			"zone": &schema.StringAttribute{
				Optional: true,
				Computed: true,
			},
			"sub_zone": &schema.StringAttribute{
				Optional: true,
			},
			"storage_size": &schema.Int64Attribute{
				Optional: true,
				// may be computed for certain storage required runtime types, but we will not track it if the user did not provide it
			},
			"storage_type": &schema.StringAttribute{
				Optional: true,
				// may be computed for certain runtime types, but we will not track it if the user did not provide it
			},
			"force_delete": &schema.BoolAttribute{
				Optional:    true,
				Description: "Set to `true` when you plan to delete a protected runtime like a Besu signing node. You must apply the value before you can successfully `terraform destroy` the protected runtime.",
			},
			"dns_registrations": &schema.ListAttribute{
				Optional:    true,
				ElementType: types.StringType,
			},
		},
	}
}

func (data *RuntimeResourceModel) toAPI(ctx context.Context, api *RuntimeAPIModel, diagnostics *diag.Diagnostics) {
	// required fields
	api.Type = data.Type.ValueString()
	api.Name = data.Name.ValueString()
	api.StackID = data.StackID.ValueString()
	// optional fields
	api.Config = map[string]interface{}{}
	if !data.ConfigJSON.IsNull() {
		_ = json.Unmarshal([]byte(data.ConfigJSON.ValueString()), &api.Config)
	}
	if !data.LogLevel.IsNull() {
		api.LogLevel = data.LogLevel.ValueString()
	}
	if !data.Size.IsNull() {
		api.Size = data.Size.ValueString()
	}
	if !data.Replicas.IsNull() && !data.Replicas.IsUnknown() {
		replicas := data.Replicas.ValueInt64()
		api.Replicas = &replicas
	}
	if !data.Zone.IsNull() {
		api.Zone = data.Zone.ValueString()
	}
	if !data.Stopped.IsNull() {
		api.Stopped = data.Stopped.ValueBool()
	}
	if !data.Zone.IsNull() {
		api.Zone = data.Zone.ValueString()
	}
	if !data.SubZone.IsNull() {
		api.SubZone = data.SubZone.ValueString()
	}
	if !data.StorageSize.IsNull() {
		api.StorageSize = data.StorageSize.ValueInt64()
	}
	if !data.StorageType.IsNull() {
		api.StorageType = data.StorageType.ValueString()
	}
	if !data.DNSRegistrations.IsNull() {
		diag := data.DNSRegistrations.ElementsAs(ctx, &api.DNSRegistrations, false)
		if diag.HasError() {
			diagnostics.Append(diag...)
		}
	}
}

func (api *RuntimeAPIModel) toData(ctx context.Context, data *RuntimeResourceModel, diagnostics *diag.Diagnostics) {
	data.ID = types.StringValue(api.ID)
	data.EnvironmentMemberID = types.StringValue(api.EnvironmentMemberID)
	data.LogLevel = types.StringValue(api.LogLevel)
	data.Size = types.StringValue(api.Size)
	if api.Replicas != nil && !data.Replicas.IsNull() {
		data.Replicas = types.Int64Value(*api.Replicas)
	}
	data.Zone = types.StringValue(api.Zone)
	data.Stopped = types.BoolValue(api.Stopped)
	data.Zone = types.StringValue(api.Zone)
	if api.SubZone != "" { // the API should only return a subzone if a subzone was specified
		data.SubZone = types.StringValue(api.SubZone)
	}
	// For storage - it is optional for the user and conditional for the runtime based on its type.
	// We can't mark it computed as a result, so we only track API storage state if the user provided desired
	// storage state.
	if api.StorageSize > 0 && !data.StorageSize.IsNull() {
		data.StorageSize = types.Int64Value(api.StorageSize)
	}
	if api.StorageType != "" && !data.StorageType.IsNull() {
		data.StorageType = types.StringValue(api.StorageType)
	}
	if len(api.DNSRegistrations) > 0 {
		var diag diag.Diagnostics
		data.DNSRegistrations, diag = types.ListValueFrom(ctx, types.StringType, api.DNSRegistrations)
		if diag.HasError() {
			diagnostics.Append(diag...)
		}
	}
}

func (r *runtimeResource) apiPath(data *RuntimeResourceModel) string {
	path := fmt.Sprintf("/api/v1/environments/%s/runtimes", data.Environment.ValueString())
	if data.ID.ValueString() != "" {
		path = path + "/" + data.ID.ValueString()
	}

	if data.ForceDelete.ValueBool() {
		path = path + "?force=true"
	}

	return path
}

func (r *runtimeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {

	var data RuntimeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)

	var api RuntimeAPIModel
	data.toAPI(ctx, &api, &resp.Diagnostics)
	ok, _ := r.apiRequest(ctx, http.MethodPost, r.apiPath(&data), api, &api, &resp.Diagnostics)
	if !ok {
		return
	}

	api.toData(ctx, &data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, data)...)

}

func (r *runtimeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {

	var data RuntimeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("id"), &data.ID)...)

	// Read full current object
	var api RuntimeAPIModel
	if ok, _ := r.apiRequest(ctx, http.MethodGet, r.apiPath(&data), nil, &api, &resp.Diagnostics); !ok {
		return
	}

	// Update from plan
	data.toAPI(ctx, &api, &resp.Diagnostics)
	if ok, _ := r.apiRequest(ctx, http.MethodPut, r.apiPath(&data), api, &api, &resp.Diagnostics); !ok {
		return
	}

	api.toData(ctx, &data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, data)...)
}

func (r *runtimeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data RuntimeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)

	var api RuntimeAPIModel
	api.ID = data.ID.ValueString()
	ok, status := r.apiRequest(ctx, http.MethodGet, r.apiPath(&data), nil, &api, &resp.Diagnostics, Allow404())
	if !ok {
		return
	}
	if status == 404 {
		resp.State.RemoveResource(ctx)
		return
	}

	api.toData(ctx, &data, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, data)...)
}

func (r *runtimeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data RuntimeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)

	_, _ = r.apiRequest(ctx, http.MethodDelete, r.apiPath(&data), nil, nil, &resp.Diagnostics, Allow404())

	r.waitForRemoval(ctx, r.apiPath(&data), &resp.Diagnostics)
}
