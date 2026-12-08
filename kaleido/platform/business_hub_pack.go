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
	"net/url"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/kaleido-io/terraform-provider-kaleido/kaleido/kaleidobase"
)

// businessHubPackAvailableTimeout is how long an install or upgrade waits for the Business
// Hub to list the version as available.
var businessHubPackAvailableTimeout = 5 * time.Minute

type BusinessHubPackResourceModel struct {
	ID          types.String `tfsdk:"id"`
	Environment types.String `tfsdk:"environment"`
	Service     types.String `tfsdk:"service"`
	Name        types.String `tfsdk:"name"`
	Version     types.String `tfsdk:"version"`
	URN         types.String `tfsdk:"urn"`
	Created     types.String `tfsdk:"created"`
	Updated     types.String `tfsdk:"updated"`
}

// BusinessHubPackAPIModel is an installed pack as the Business Hub returns it. Only the
// fields this resource reads are listed.
type BusinessHubPackAPIModel struct {
	URN     string     `json:"urn,omitempty"`
	Name    string     `json:"name,omitempty"`
	Version string     `json:"version,omitempty"`
	Created *time.Time `json:"created,omitempty"`
	Updated *time.Time `json:"updated,omitempty"`
}

// BusinessHubPackInstallAPIModel is the POST body that installs a pack.
type BusinessHubPackInstallAPIModel struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// BusinessHubPackUpgradeAPIModel is the PUT body that upgrades an installed pack.
type BusinessHubPackUpgradeAPIModel struct {
	Version string `json:"version"`
}

// BusinessHubConfigAPIModel is the part of the Business Hub's configuration that lists the
// packs it has found in its registry namespace, each at its newest version.
type BusinessHubConfigAPIModel struct {
	AvailablePacks []BusinessHubAvailablePackAPIModel `json:"availablePacks"`
}

type BusinessHubAvailablePackAPIModel struct {
	Pack    string `json:"pack"`
	Version string `json:"version"`
}

func BusinessHubPackResourceFactory() resource.Resource {
	return &business_hub_packResource{}
}

type business_hub_packResource struct {
	commonResource
}

func (r *business_hub_packResource) Metadata(_ context.Context, _ resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = "kaleido_platform_business_hub_pack"
}

func (r *business_hub_packResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Installs a pack in a Business Hub. The pack's file is published first to the artifact registry namespace the Business Hub loads packs from (kaleido_platform_ars_file_tag), tagged with the pack's version. Creating this resource installs that version, changing the version upgrades the installed pack in place, and destroying the resource uninstalls the pack with its views, pages, actions and menu.",
		Attributes: map[string]schema.Attribute{
			"id": &schema.StringAttribute{
				Computed:      true,
				Description:   "The pack's name",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"environment": &schema.StringAttribute{
				Required:      true,
				Description:   "Environment ID",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"service": &schema.StringAttribute{
				Required:      true,
				Description:   "Business Hub service ID",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": &schema.StringAttribute{
				Required:      true,
				Description:   "Name of the pack, as the Business Hub lists it among its available packs",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"version": &schema.StringAttribute{
				Required:    true,
				Description: "Version of the pack to install. It must be the version the Business Hub lists as available, which is the one published to its registry namespace. Changing it upgrades the installed pack. An install or upgrade waits up to five minutes for the hub to list the version, asking again with an increasing delay.",
			},
			"urn": &schema.StringAttribute{
				Computed:      true,
				Description:   "URN of the installed pack",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"created": &schema.StringAttribute{
				Computed:      true,
				Description:   "Time the pack was installed",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"updated": &schema.StringAttribute{
				Computed:    true,
				Description: "Time the pack was last installed or upgraded",
			},
		},
	}
}

func (r *business_hub_packResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.commonResource.Configure(ctx, req, resp)
}

func (r *business_hub_packResource) packsPath(data *BusinessHubPackResourceModel) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/packs", data.Environment.ValueString(), data.Service.ValueString())
}

func (r *business_hub_packResource) packPath(data *BusinessHubPackResourceModel) string {
	return fmt.Sprintf("%s/%s", r.packsPath(data), url.PathEscape(data.Name.ValueString()))
}

func (r *business_hub_packResource) configPath(data *BusinessHubPackResourceModel) string {
	return fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/config", data.Environment.ValueString(), data.Service.ValueString())
}

// waitForAvailableVersion waits until the Business Hub lists the pack at the version to
// install. The hub refuses to install any other version, and it reads its registry
// namespace on its own schedule, so a version published a moment ago is not listed at
// once. It asks again with an increasing delay, and gives up with an error after
// businessHubPackAvailableTimeout. Returns true when the version is listed.
func (r *business_hub_packResource) waitForAvailableVersion(ctx context.Context, data *BusinessHubPackResourceModel, diagnostics *diag.Diagnostics) bool {
	name := data.Name.ValueString()
	version := data.Version.ValueString()

	// The timeout bounds the waiting between asks, not an ask itself: a request cut short
	// by it would be reported as a failed request and hide why the wait ended.
	waitCtx, cancel := context.WithTimeout(ctx, businessHubPackAvailableTimeout)
	defer cancel()

	cancelInfo := APICancelInfo()
	listedVersion := ""
	requestFailed := false
	err := kaleidobase.Retry.Do(waitCtx, fmt.Sprintf("pack-available %s %s", name, version), func(attempt int) (retry bool, err error) {
		var config BusinessHubConfigAPIModel
		ok, _ := r.apiRequest(ctx, http.MethodGet, r.configPath(data), nil, &config, diagnostics, cancelInfo)
		if !ok {
			requestFailed = true
			return false, fmt.Errorf("pack-available check failed") // already set in diag
		}
		listedVersion = ""
		for _, available := range config.AvailablePacks {
			if available.Pack == name {
				listedVersion = available.Version
			}
		}
		cancelInfo.CancelInfo = fmt.Sprintf("(waiting for the Business Hub to list pack %s at version %s - listed: %q)", name, version, listedVersion)
		if listedVersion != version {
			return true, fmt.Errorf("version %s not listed yet", version)
		}
		return false, nil
	})
	if err == nil {
		return true
	}
	if !requestFailed {
		listed := "The hub does not list the pack at all."
		if listedVersion != "" {
			listed = fmt.Sprintf("The hub lists the pack at version %s.", listedVersion)
		}
		diagnostics.AddError(
			"Pack version not available in the Business Hub",
			fmt.Sprintf("The Business Hub did not list pack %s at version %s within %s. %s Check that the pack's file is published to the registry namespace the hub loads packs from, tagged with this version, and that no newer version is published there.", name, version, businessHubPackAvailableTimeout, listed),
		)
	}
	return false
}

func (r *business_hub_packResource) toData(api *BusinessHubPackAPIModel, data *BusinessHubPackResourceModel) {
	// Note: environment and service are not returned by the API, they remain as set in the resource
	data.ID = types.StringValue(api.Name)
	data.Name = types.StringValue(api.Name)
	data.Version = types.StringValue(api.Version)
	data.URN = types.StringValue(api.URN)
	data.Created = timeAttr(api.Created)
	data.Updated = timeAttr(api.Updated)
}

func (r *business_hub_packResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data BusinessHubPackResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !r.waitForAvailableVersion(ctx, &data, &resp.Diagnostics) {
		return
	}

	install := BusinessHubPackInstallAPIModel{
		Name:    data.Name.ValueString(),
		Version: data.Version.ValueString(),
	}
	var api BusinessHubPackAPIModel
	ok, _ := r.apiRequest(ctx, http.MethodPost, r.packsPath(&data), &install, &api, &resp.Diagnostics)
	if !ok {
		return
	}

	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *business_hub_packResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data BusinessHubPackResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var api BusinessHubPackAPIModel
	ok, status := r.apiRequest(ctx, http.MethodGet, r.packPath(&data), nil, &api, &resp.Diagnostics, Allow404())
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

func (r *business_hub_packResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data BusinessHubPackResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !r.waitForAvailableVersion(ctx, &data, &resp.Diagnostics) {
		return
	}

	// Every other attribute forces replacement, so the version is all there is to send
	upgrade := BusinessHubPackUpgradeAPIModel{Version: data.Version.ValueString()}
	var api BusinessHubPackAPIModel
	ok, _ := r.apiRequest(ctx, http.MethodPut, r.packPath(&data), &upgrade, &api, &resp.Diagnostics)
	if !ok {
		return
	}

	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *business_hub_packResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data BusinessHubPackResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, _ = r.apiRequest(ctx, http.MethodDelete, r.packPath(&data), nil, nil, &resp.Diagnostics, Allow404())
	r.waitForRemoval(ctx, r.packPath(&data), &resp.Diagnostics)
}
