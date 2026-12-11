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

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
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
	StreamFactoryID       types.String `tfsdk:"stream_factory_id"`
	StreamFactoryVersion  types.String `tfsdk:"stream_factory_version"`
}

type ConnectorStandardStreamDeployAPIModel struct {
	Name                  string `json:"name,omitempty"`
	Description           string `json:"description,omitempty"`
	ConfigProfileNameOrID string `json:"configProfileNameOrId,omitempty"`
}

// ConnectorStandardStreamAPIModel is the part of the engine's Stream this resource reads.
// streamFactoryVersion is absent on a connector runtime that predates versioned stream factories,
// and on a stream built before versions were recorded.
type ConnectorStandardStreamAPIModel struct {
	ID                   string `json:"id,omitempty"`
	Name                 string `json:"name,omitempty"`
	StreamFactoryID      string `json:"streamFactoryId,omitempty"`
	StreamFactoryVersion string `json:"streamFactoryVersion,omitempty"`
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

var _ resource.ResourceWithModifyPlan = &connectorStandardStreamResource{}

// connectorStandardStreamTemplateAPIModel is the part of a standard stream template this resource
// needs: the stream factory its streams are built from.
type connectorStandardStreamTemplateAPIModel struct {
	StreamFactory string `json:"streamFactory,omitempty"`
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
					"Changing it rebuilds the stream with the new profile's value; removing it rebuilds the stream with its standard stream template's config, as if it had been deployed without one. " +
					"The profile's value is copied into the stream when it is rebuilt: a later change to the profile itself reaches the stream only when something else rebuilds it.",
			},
			"stream_factory_id": &schema.StringAttribute{
				Computed:      true,
				Description:   "ID of the stream factory the stream was built from.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"stream_factory_version": &schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Version of the stream factory the stream was last built from. Set it to the factory's version " +
					"(kaleido_platform_connector_stream_factory.<name>.version) to keep the stream built from the factory as it is deployed: " +
					"when the factory is upgraded, the stream is rebuilt from it in place - its position in the event source is kept. " +
					"A stream can only be built from the factory's current version, or from the latest template version when the factory is upgraded to it in the same apply; " +
					"any other value is refused at plan time. " +
					"If omitted, the stream is left as built until something else about it changes. " +
					"Null when the connector service does not record stream factory versions.",
				// No UseStateForUnknown: when the stream is rebuilt for another reason, the rebuild records
				// the factory's current version, which may be newer than the one in state.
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
	data.StreamFactoryID = optionalString(api.StreamFactoryID)
	data.StreamFactoryVersion = optionalString(api.StreamFactoryVersion)
}

// checkStreamFactoryVersionBuilt fails the apply when the stream was not built from the factory
// version the configuration asked for. Streams cannot be pinned to an older factory version, so
// this means the factory is not at that version - usually because it has not been upgraded yet.
func checkStreamFactoryVersionBuilt(requested types.String, api *ConnectorStandardStreamAPIModel, diagnostics *diag.Diagnostics) {
	if requested.IsNull() || requested.IsUnknown() || requested.ValueString() == api.StreamFactoryVersion {
		return
	}
	diagnostics.AddAttributeError(path.Root("stream_factory_version"), "Stream not built from the requested factory version",
		fmt.Sprintf("Stream %q was asked to be built from version %q of its stream factory, but was built from %q - the version the factory is deployed at. "+
			"A stream is always built from its factory's current version: upgrade the factory first, or reference its version attribute so the two move together.",
			api.Name, requested.ValueString(), api.StreamFactoryVersion))
}

// ModifyPlan refuses, at plan time, a stream_factory_version the stream could not be built from. A
// stream is always built from its factory's version at the time of the rebuild, which after this
// apply can only be the version the factory is deployed at now, or - if the factory is upgraded in the
// same apply - the newest template the connector stores, the one version a factory upgrade can reach.
// The factory resource's own planned version is not visible here, so a value equal to the latest
// template is accepted on the expectation that the factory moves to it; if it does not, the apply
// still fails after the rebuild with the same reason.
func (r *connectorStandardStreamResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return // destroy
	}
	var plan ConnectorStandardStreamResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.StreamFactoryVersion.IsNull() || plan.StreamFactoryVersion.IsUnknown() {
		return
	}
	if plan.Environment.IsUnknown() || plan.Service.IsUnknown() || plan.Name.IsUnknown() {
		return // checked at apply, once known
	}
	var state ConnectorStandardStreamResourceModel
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		if resp.Diagnostics.HasError() || plan.StreamFactoryVersion.Equal(state.StreamFactoryVersion) {
			return // nothing to rebuild for
		}
	}
	factory, ok := r.lookupFactory(ctx, &plan, &state, &resp.Diagnostics)
	if !ok {
		return
	}
	requested := plan.StreamFactoryVersion.ValueString()
	if factory.Version == requested {
		return
	}
	latest := ""
	if factory.Name != "" {
		var versions []ConnectorTemplateVersionAPIModel
		p := fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/metadata/connector-stream-factories/%s/versions",
			plan.Environment.ValueString(), plan.Service.ValueString(), url.PathEscape(factory.Name))
		ok, status := r.apiRequest(ctx, http.MethodGet, p, nil, &versions, &resp.Diagnostics, Allow404())
		if !ok {
			return
		}
		if status != http.StatusNotFound {
			for _, v := range versions {
				if v.Latest {
					latest = v.Version
				}
			}
		}
	}
	if latest == requested && factoryCanMoveTo(factory.Version, latest) {
		return // the factory can be upgraded to it in this apply
	}
	deployed := factory.Version
	if deployed == "" {
		deployed = "no recorded version"
	} else {
		deployed = fmt.Sprintf("%q", deployed)
	}
	available := fmt.Sprintf("Its stream factory %q is deployed at %s", factory.Name, deployed)
	if latest != "" && latest != factory.Version {
		available += fmt.Sprintf(", and can be upgraded to %q", latest)
	}
	resp.Diagnostics.AddAttributeError(path.Root("stream_factory_version"), "Stream factory version not available",
		fmt.Sprintf("Stream %q cannot be built from version %q of its stream factory. %s. "+
			"A stream is always built from its factory's current version: reference the factory's version attribute "+
			"(kaleido_platform_connector_stream_factory.<name>.version) so the two move together.",
			plan.Name.ValueString(), requested, available))
}

// factoryCanMoveTo reports whether a factory deployed at `deployed` can be upgraded to `target`.
// A factory with no recorded version predates versioning, so any version is forward from it.
func factoryCanMoveTo(deployed, target string) bool {
	if deployed == "" {
		return true
	}
	d, err1 := version.NewVersion(deployed)
	t, err2 := version.NewVersion(target)
	if err1 != nil || err2 != nil {
		return true // not semver: let the connector service decide
	}
	return d.LessThan(t)
}

// lookupFactory finds the stream factory the stream is (or will be) built from, and the version it
// is deployed at. An existing stream names its factory by ID; a new one takes it from its standard
// stream template. A factory that is not deployed yet - created in the same apply - has no version.
func (r *connectorStandardStreamResource) lookupFactory(ctx context.Context, plan, state *ConnectorStandardStreamResourceModel, diagnostics *diag.Diagnostics) (*ConnectorStreamFactoryAPIModel, bool) {
	nameOrID := state.StreamFactoryID.ValueString()
	if nameOrID == "" {
		var tmpl connectorStandardStreamTemplateAPIModel
		if ok, _ := r.apiRequest(ctx, http.MethodGet, r.metadataPath(plan, ""), nil, &tmpl, diagnostics); !ok {
			return nil, false
		}
		nameOrID = tmpl.StreamFactory
	}
	factory := &ConnectorStreamFactoryAPIModel{Name: nameOrID}
	if nameOrID == "" {
		return factory, true
	}
	p := fmt.Sprintf("/endpoint/%s/%s/rest/api/v1/stream-factories/%s",
		plan.Environment.ValueString(), plan.Service.ValueString(), url.PathEscape(nameOrID))
	ok, status := r.apiRequest(ctx, http.MethodGet, p, nil, factory, diagnostics, Allow404())
	if !ok {
		return nil, false
	}
	if status == http.StatusNotFound {
		return &ConnectorStreamFactoryAPIModel{Name: nameOrID}, true
	}
	return factory, true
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
	requested := data.StreamFactoryVersion
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	checkStreamFactoryVersionBuilt(requested, &api, &resp.Diagnostics)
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

// Update rebuilds the stream in place from its stream factory as it is deployed now, with any change
// to the description or config profile applied. The stream keeps its ID and its position in the
// event source. /deploy cannot be used here: it only creates streams, and refuses one that exists.
func (r *connectorStandardStreamResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data, state ConnectorStandardStreamResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.ID = state.ID

	factoryID := state.StreamFactoryID.ValueString()
	if factoryID == "" {
		// State written before this attribute existed: look the factory up on the stream.
		var current ConnectorStandardStreamAPIModel
		if ok, _ := r.apiRequest(ctx, http.MethodGet, r.instancePath(&data), nil, &current, &resp.Diagnostics); !ok {
			return
		}
		factoryID = current.StreamFactoryID
	}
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
	} else if data.ConfigProfileNameOrID.IsNull() && !state.ConfigProfileNameOrID.IsNull() {
		if !r.applyTemplateConfig(ctx, &data, &stream, &resp.Diagnostics) {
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
	requested := data.StreamFactoryVersion
	r.toData(&api, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
	checkStreamFactoryVersionBuilt(requested, &api, &resp.Diagnostics)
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

// applyTemplateConfig puts back the config the stream's standard stream template gives it - its
// handler config, or the parameters its factory maps to one - so that removing a config profile
// leaves the stream as deploying it without one would. The rest of the stream is kept as it is.
func (r *connectorStandardStreamResource) applyTemplateConfig(ctx context.Context, data *ConnectorStandardStreamResourceModel, stream *connectorFactoryStreamAPIModel, diagnostics *diag.Diagnostics) bool {
	var tmpl struct {
		EventSource json.RawMessage `json:"eventSource,omitempty"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
	}
	if ok, _ := r.apiRequest(ctx, http.MethodGet, r.metadataPath(data, ""), nil, &tmpl, diagnostics); !ok {
		return false
	}
	var es, tmplES map[string]any
	for _, d := range []struct {
		raw json.RawMessage
		out *map[string]any
	}{{stream.EventSource, &es}, {tmpl.EventSource, &tmplES}} {
		if len(d.raw) > 0 {
			if err := json.Unmarshal(d.raw, d.out); err != nil {
				diagnostics.AddError("Unexpected stream event source", err.Error())
				return false
			}
		}
	}
	if es == nil {
		es = map[string]any{}
	}
	handler, _ := es["handler"].(map[string]any)
	if handler == nil {
		handler = map[string]any{}
	}
	delete(handler, "config")
	if tmplHandler, _ := tmplES["handler"].(map[string]any); tmplHandler != nil && tmplHandler["config"] != nil {
		handler["config"] = tmplHandler["config"]
		// The connector service drops a handler config whose event source has no type.
		es["type"] = "handler"
	}
	es["handler"] = handler
	b, err := json.Marshal(es)
	if err != nil {
		diagnostics.AddError("Unexpected stream event source", err.Error())
		return false
	}
	stream.EventSource = b
	stream.Parameters = nil
	if len(tmpl.Parameters) > 0 && string(tmpl.Parameters) != "null" {
		stream.Parameters = tmpl.Parameters
	}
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
