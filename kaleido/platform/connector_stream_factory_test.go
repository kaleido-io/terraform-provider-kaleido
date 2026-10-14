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
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/aidarkhanov/nanoid"
	"github.com/gorilla/mux"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── Mock connector service ──────────────────────────────────────────────────
//
// A connector service ("conn-svc") with one stream factory template, blockEvents, and one standard
// stream template, newBlocks, built from it. It behaves as connector-manager does: /deploy leaves an
// existing factory alone, standard stream /deploy only creates, and a PUT through the factory's own
// API rebuilds a stream in place.

const (
	connSvc        = "conn-svc"
	connSvcPrefix  = "/endpoint/{env}/" + connSvc + "/rest/api/v1"
	testFactory    = "blockEvents"
	testStdStream  = "newBlocks"
	factoryAddr    = "kaleido_platform_connector_stream_factory.block_events"
	stdStreamAddr  = "kaleido_platform_connector_standard_stream.new_blocks"
	profileDefault = "fcp:blockEvDflt"
	profileFast    = "fcp:blockEvFast"
)

type mockConnectorStream struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     *string         `json:"description,omitempty"`
	Started         *bool           `json:"started,omitempty"`
	Transform       json.RawMessage `json:"transform,omitempty"`
	EventSource     map[string]any  `json:"eventSource,omitempty"`
	EventProcessor  map[string]any  `json:"eventProcessor,omitempty"`
	Parameters      json.RawMessage `json:"parameters,omitempty"`
	StreamFactoryID string          `json:"streamFactoryId,omitempty"`
	Checkpoint      map[string]any  `json:"checkpoint,omitempty"`
}

type mockConnectorStreams struct {
	factories map[string]*ConnectorStreamFactoryAPIModel
	streams   map[string]*mockConnectorStream
	profiles  map[string]map[string]any
	// Bodies of every rebuild PUT, in order.
	rebuilds []map[string]any
}

func (m *mockConnectorStreams) factory(nameOrID string) *ConnectorStreamFactoryAPIModel {
	for _, f := range m.factories {
		if f.Name == nameOrID || f.ID == nameOrID {
			return f
		}
	}
	return nil
}

func (mp *mockPlatform) registerConnectorStreamMocks() {
	m := &mockConnectorStreams{
		factories: map[string]*ConnectorStreamFactoryAPIModel{},
		streams:   map[string]*mockConnectorStream{},
		profiles: map[string]map[string]any{
			profileDefault: {"pollingInterval": "1s"},
			profileFast:    {"pollingInterval": "100ms"},
		},
	}
	mp.connectorStreams = m
	reg := func(p, method string, h http.HandlerFunc) { mp.register(connSvcPrefix+p, method, h) }
	errBody := func(code, msg string) map[string]string { return map[string]string{"error": code + ": " + msg} }

	reg("/metadata/connector-stream-factories/{sf}/deploy", http.MethodPost, func(res http.ResponseWriter, req *http.Request) {
		name := mux.Vars(req)["sf"]
		if f := m.factory(name); f != nil {
			mp.respond(res, f, http.StatusOK) // no-op if it exists
			return
		}
		f := &ConnectorStreamFactoryAPIModel{ID: "sf-" + nanoid.New(), Name: name}
		m.factories[name] = f
		mp.respond(res, f, http.StatusOK)
	})
	reg("/stream-factories/{sf}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		if f := m.factory(mux.Vars(req)["sf"]); f != nil {
			mp.respond(res, f, http.StatusOK)
			return
		}
		mp.respond(res, nil, http.StatusNotFound)
	})
	reg("/stream-factories/{sf}", http.MethodDelete, func(res http.ResponseWriter, req *http.Request) {
		if f := m.factory(mux.Vars(req)["sf"]); f != nil {
			delete(m.factories, f.Name)
		}
		mp.respond(res, nil, http.StatusNoContent)
	})

	reg("/metadata/standard-streams/{ss}/deploy", http.MethodPost, func(res http.ResponseWriter, req *http.Request) {
		var in ConnectorStandardStreamDeployAPIModel
		mp.getBody(req, &in)
		if _, exists := m.streams[in.Name]; exists {
			// As the engine: /deploy only creates
			mp.respond(res, errBody("KA210000", "stream exists"), http.StatusConflict)
			return
		}
		f := m.factory(testFactory)
		if f == nil {
			mp.respond(res, errBody("KA190001", "stream factory not deployed"), http.StatusBadRequest)
			return
		}
		started := true
		s := &mockConnectorStream{
			ID: "st-" + nanoid.New(), Name: in.Name, Started: &started,
			EventSource:     map[string]any{"type": "handler", "handler": map[string]any{"name": "blocks", "provider": "evm", "config": map[string]any{}}},
			EventProcessor:  map[string]any{"type": "handler", "handler": map[string]any{"name": "dispatch"}},
			StreamFactoryID: f.ID,
			Checkpoint:      map[string]any{"block": 1234},
		}
		if in.Description != "" {
			s.Description = &in.Description
		}
		if in.ConfigProfileNameOrID != "" {
			s.EventSource["handler"].(map[string]any)["config"] = m.profiles[in.ConfigProfileNameOrID]
		}
		m.streams[in.Name] = s
		mp.respond(res, s, http.StatusOK)
	})
	reg("/streams/{stream}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		for _, s := range m.streams {
			if s.Name == mux.Vars(req)["stream"] || s.ID == mux.Vars(req)["stream"] {
				mp.respond(res, s, http.StatusOK)
				return
			}
		}
		mp.respond(res, nil, http.StatusNotFound)
	})
	reg("/streams/{stream}", http.MethodDelete, func(res http.ResponseWriter, req *http.Request) {
		delete(m.streams, mux.Vars(req)["stream"])
		mp.respond(res, nil, http.StatusNoContent)
	})
	reg("/stream-factories/{sf}/api/streams/{stream}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		f, s := m.factory(mux.Vars(req)["sf"]), m.streams[mux.Vars(req)["stream"]]
		if f == nil || s == nil || s.StreamFactoryID != f.ID {
			mp.respond(res, nil, http.StatusNotFound)
			return
		}
		mp.respond(res, s, http.StatusOK)
	})
	reg("/stream-factories/{sf}/api/streams/{stream}", http.MethodPut, func(res http.ResponseWriter, req *http.Request) {
		f, s := m.factory(mux.Vars(req)["sf"]), m.streams[mux.Vars(req)["stream"]]
		require.NotNil(mp.t, f)
		require.NotNil(mp.t, s)
		var body map[string]any
		mp.getBody(req, &body)
		m.rebuilds = append(m.rebuilds, body)
		var in mockConnectorStream
		b, _ := json.Marshal(body)
		require.NoError(mp.t, json.Unmarshal(b, &in))
		handler, _ := in.EventSource["handler"].(map[string]any)
		if _, hasConfig := handler["config"]; hasConfig && len(in.Parameters) > 0 && string(in.Parameters) != "null" {
			mp.respond(res, errBody("KA210001", "config not allowed with a config mapping"), http.StatusBadRequest)
			return
		}
		// Rebuilt in place from the factory as it is now: same ID, same checkpoint.
		s.Description, s.Started, s.Transform, s.EventSource, s.EventProcessor, s.Parameters =
			in.Description, in.Started, in.Transform, in.EventSource, in.EventProcessor, in.Parameters
		mp.respond(res, s, http.StatusOK)
	})
	reg("/config-profiles/{profile}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		id := mux.Vars(req)["profile"]
		if v, ok := m.profiles[id]; ok {
			mp.respond(res, map[string]any{"id": id, "name": id, "value": v}, http.StatusOK)
			return
		}
		mp.respond(res, nil, http.StatusNotFound)
	})
}

// ─── Configurations ──────────────────────────────────────────────────────────

const factoryConfig = `
resource "kaleido_platform_connector_stream_factory" "block_events" {
  environment = "test-env"
  service     = "conn-svc"
  name        = "blockEvents"
}
`

func stdStreamConfig(profile, description string) string {
	extra := ""
	if description != "" {
		extra += fmt.Sprintf("  description = %q\n", description)
	}
	return fmt.Sprintf(`
resource "kaleido_platform_connector_standard_stream" "new_blocks" {
  environment               = "test-env"
  service                   = "conn-svc"
  name                      = "newBlocks"
  config_profile_name_or_id = %q
%s  depends_on                = [kaleido_platform_connector_stream_factory.block_events]
}
`, profile, extra)
}

func countCalls(mp *mockPlatform, call string) int {
	n := 0
	for _, c := range mp.calls {
		if c == call {
			n++
		}
	}
	return n
}

const (
	rebuildCall = "PUT " + connSvcPrefix + "/stream-factories/{sf}/api/streams/{stream}"
	deployCall  = "POST " + connSvcPrefix + "/metadata/standard-streams/{ss}/deploy"
)

// ─── Standard stream ─────────────────────────────────────────────────────────

// Changing the config profile re-applies the stream in place with the new profile's value. Before,
// the update went to /deploy, which refuses a stream that exists.
func TestConnectorStandardStreamConfigProfileChange(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	var streamID string

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + factoryConfig + stdStreamConfig(profileDefault, ""),
				Check: func(s *terraform.State) error {
					streamID = s.RootModule().Resources[stdStreamAddr].Primary.ID
					return nil
				},
			},
			{
				Config: providerConfig + factoryConfig + stdStreamConfig(profileFast, ""),
				Check: func(s *terraform.State) error {
					assert.Equal(t, streamID, s.RootModule().Resources[stdStreamAddr].Primary.ID, "updated in place")
					st := mp.connectorStreams.streams[testStdStream]
					assert.Equal(t, map[string]any{"pollingInterval": "100ms"}, st.EventSource["handler"].(map[string]any)["config"])
					assert.Equal(t, map[string]any{"block": 1234}, st.Checkpoint)
					return nil
				},
			},
			{Config: providerConfig + factoryConfig + stdStreamConfig(profileFast, ""), PlanOnly: true},
		},
	})
	assert.Equal(t, 1, countCalls(mp, deployCall))
	assert.Equal(t, 1, countCalls(mp, rebuildCall))
}

// A description change is applied the same way, keeping the stream's config.
func TestConnectorStandardStreamDescriptionChange(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig + stdStreamConfig(profileDefault, "")},
			{
				Config: providerConfig + factoryConfig + stdStreamConfig(profileDefault, "Blocks, renamed"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(stdStreamAddr, "description", "Blocks, renamed"),
					func(*terraform.State) error {
						st := mp.connectorStreams.streams[testStdStream]
						assert.Equal(t, "Blocks, renamed", *st.Description)
						assert.Equal(t, map[string]any{"pollingInterval": "1s"}, st.EventSource["handler"].(map[string]any)["config"], "config kept")
						return nil
					},
				),
			},
		},
	})
	assert.Equal(t, 1, countCalls(mp, deployCall))
	assert.Equal(t, 1, countCalls(mp, rebuildCall))
}

// A stream built through the factory's config mapping is re-applied from its parameters alone - the
// engine refuses config alongside them.
func TestConnectorStandardStreamRebuildFromParameters(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig + stdStreamConfig(profileDefault, "")},
			{
				PreConfig: func() {
					mp.connectorStreams.streams[testStdStream].Parameters = json.RawMessage(`{"fromBlock":"latest"}`)
				},
				Config: providerConfig + factoryConfig + stdStreamConfig(profileDefault, "With parameters"),
			},
		},
	})
	require.Len(t, mp.connectorStreams.rebuilds, 1)
	body := mp.connectorStreams.rebuilds[0]
	assert.Equal(t, map[string]any{"fromBlock": "latest"}, body["parameters"])
	_, hasConfig := body["eventSource"].(map[string]any)["handler"].(map[string]any)["config"]
	assert.False(t, hasConfig)
}

func TestWithoutHandlerConfigBadJSON(t *testing.T) {
	var d diag.Diagnostics
	withoutHandlerConfig(json.RawMessage(`not json`), &d)
	assert.True(t, d.HasError())
}
