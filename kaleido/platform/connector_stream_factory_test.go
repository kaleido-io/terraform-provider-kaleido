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
	"regexp"
	"testing"

	"github.com/aidarkhanov/nanoid"
	"github.com/gorilla/mux"
	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ─── Mock connector service ──────────────────────────────────────────────────
//
// A connector service ("conn-svc") with one stream factory template, blockEvents, and one standard
// stream template, newBlocks, built from it. It behaves as connector-manager does with versioned
// stream factories: /deploy leaves an existing factory alone, /upgrade only moves to the latest
// template, a stream records the factory version it was built from, and only a PUT through the
// factory's own API rebuilds it.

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
	ID                   string          `json:"id"`
	Name                 string          `json:"name"`
	Description          *string         `json:"description,omitempty"`
	Started              *bool           `json:"started,omitempty"`
	Transform            json.RawMessage `json:"transform,omitempty"`
	EventSource          map[string]any  `json:"eventSource,omitempty"`
	EventProcessor       map[string]any  `json:"eventProcessor,omitempty"`
	Parameters           json.RawMessage `json:"parameters,omitempty"`
	StreamFactoryID      string          `json:"streamFactoryId,omitempty"`
	StreamFactoryVersion string          `json:"streamFactoryVersion,omitempty"`
	Checkpoint           map[string]any  `json:"checkpoint,omitempty"`
}

type mockConnectorStreams struct {
	// Stored stream factory template versions, ascending; the last is latest. Empty simulates a
	// connector runtime that predates versioned stream factories: no version is recorded, and the
	// /versions route does not exist.
	templateVersions []string
	factories        map[string]*ConnectorStreamFactoryAPIModel
	streams          map[string]*mockConnectorStream
	profiles         map[string]map[string]any
	// Bodies of every rebuild PUT, in order.
	rebuilds []map[string]any
	// The standard stream template's own config: a handler config, or parameters for the
	// factory's config mapping.
	templateConfig     map[string]any
	templateParameters json.RawMessage
}

func (m *mockConnectorStreams) latest() string {
	if len(m.templateVersions) == 0 {
		return ""
	}
	return m.templateVersions[len(m.templateVersions)-1]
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
		templateVersions: []string{"2026.10.0"},
		factories:        map[string]*ConnectorStreamFactoryAPIModel{},
		streams:          map[string]*mockConnectorStream{},
		profiles: map[string]map[string]any{
			profileDefault: {"pollingInterval": "1s"},
			profileFast:    {"pollingInterval": "100ms"},
		},
		templateConfig: map[string]any{"pollingInterval": "5s"},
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
		f := &ConnectorStreamFactoryAPIModel{ID: "sf-" + nanoid.New(), Name: name, Version: m.latest()}
		m.factories[name] = f
		mp.respond(res, f, http.StatusOK)
	})
	reg("/metadata/connector-stream-factories/{sf}/upgrade", http.MethodPost, func(res http.ResponseWriter, req *http.Request) {
		f := m.factory(mux.Vars(req)["sf"])
		if f == nil {
			mp.respond(res, errBody("KA190000", "stream factory not deployed"), http.StatusBadRequest)
			return
		}
		if latest := m.latest(); latest != "" {
			if f.Version == "" || version.Must(version.NewVersion(f.Version)).LessThan(version.Must(version.NewVersion(latest))) {
				f.Version = latest
			}
		}
		mp.respond(res, f, http.StatusOK)
	})
	reg("/metadata/connector-stream-factories/{sf}/versions", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		if len(m.templateVersions) == 0 {
			mp.respond(res, nil, http.StatusNotFound)
			return
		}
		out := []ConnectorTemplateVersionAPIModel{}
		for i := len(m.templateVersions) - 1; i >= 0; i-- {
			out = append(out, ConnectorTemplateVersionAPIModel{Version: m.templateVersions[i], Latest: i == len(m.templateVersions)-1, Supported: true})
		}
		mp.respond(res, out, http.StatusOK)
	})
	// The stream factory template itself: on every connector runtime, versioned or not.
	reg("/metadata/connector-stream-factories/{sf}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		if name := mux.Vars(req)["sf"]; name == testFactory {
			mp.respond(res, map[string]any{"name": name}, http.StatusOK)
			return
		}
		mp.respond(res, errBody("KA190000", "template not found"), http.StatusNotFound)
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

	reg("/metadata/standard-streams/{ss}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		tmpl := map[string]any{"name": mux.Vars(req)["ss"], "streamFactory": testFactory, "version": m.latest()}
		if len(m.templateParameters) > 0 {
			tmpl["parameters"] = m.templateParameters
		} else {
			tmpl["eventSource"] = map[string]any{"type": "handler", "handler": map[string]any{"config": m.templateConfig}}
		}
		mp.respond(res, tmpl, http.StatusOK)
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
			EventSource:          map[string]any{"type": "handler", "handler": map[string]any{"name": "blocks", "provider": "evm", "config": m.templateConfig}},
			EventProcessor:       map[string]any{"type": "handler", "handler": map[string]any{"name": "dispatch"}},
			StreamFactoryID:      f.ID,
			StreamFactoryVersion: f.Version,
			Checkpoint:           map[string]any{"block": 1234},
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
		// As the connector service: it re-encodes the event source, and one with no type comes out empty.
		if es, _ := body["eventSource"].(map[string]any); es != nil && es["type"] == nil {
			body["eventSource"] = map[string]any{}
		}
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
		s.StreamFactoryVersion = f.Version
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

const streamFactoryVersionsDataSource = `
data "kaleido_platform_connector_template_versions" "block_events" {
  environment = "test-env"
  service     = "conn-svc"
  type        = "stream_factory"
  name        = "blockEvents"
}
`

// factoryConfig renders the stream factory; version is an HCL expression, or "" to omit it.
func factoryConfig(versionExpr string) string {
	v := ""
	if versionExpr != "" {
		v = "  version     = " + versionExpr + "\n"
	}
	return `
resource "kaleido_platform_connector_stream_factory" "block_events" {
  environment = "test-env"
  service     = "conn-svc"
  name        = "blockEvents"
` + v + `}
`
}

// stdStreamConfig renders the standard stream; factoryVersionExpr is an HCL expression, or "" to
// omit stream_factory_version.
func stdStreamConfig(profile, description, factoryVersionExpr string) string {
	profileLine := ""
	if profile != "" {
		profileLine = fmt.Sprintf("  config_profile_name_or_id = %q\n", profile)
	}
	extra := ""
	if description != "" {
		extra += fmt.Sprintf("  description = %q\n", description)
	}
	if factoryVersionExpr != "" {
		extra += "  stream_factory_version = " + factoryVersionExpr + "\n"
	}
	return fmt.Sprintf(`
resource "kaleido_platform_connector_standard_stream" "new_blocks" {
  environment               = "test-env"
  service                   = "conn-svc"
  name                      = "newBlocks"
%s%s  depends_on                = [kaleido_platform_connector_stream_factory.block_events]
}
`, profileLine, extra)
}

const followFactory = "kaleido_platform_connector_stream_factory.block_events.version"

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
	upgradeCall = "POST " + connSvcPrefix + "/metadata/connector-stream-factories/{sf}/upgrade"
	rebuildCall = "PUT " + connSvcPrefix + "/stream-factories/{sf}/api/streams/{stream}"
	deployCall  = "POST " + connSvcPrefix + "/metadata/standard-streams/{ss}/deploy"
)

// ─── Stream factory ──────────────────────────────────────────────────────────

// An omitted version deploys at latest and is then held: a newer template does not change the plan.
// Setting version to the new latest upgrades in place, without replacing the factory.
func TestConnectorStreamFactoryHeldThenUpgraded(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	var factoryID string

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + factoryConfig(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(factoryAddr, "version", "2026.10.0"),
					func(s *terraform.State) error {
						factoryID = s.RootModule().Resources[factoryAddr].Primary.ID
						return nil
					},
				),
			},
			{
				PreConfig:          func() { mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"} },
				Config:             providerConfig + factoryConfig(""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				Config: providerConfig + factoryConfig(`"2026.11.0"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(factoryAddr, "version", "2026.11.0"),
					func(s *terraform.State) error {
						assert.Equal(t, factoryID, s.RootModule().Resources[factoryAddr].Primary.ID, "upgraded in place")
						assert.Equal(t, 1, countCalls(mp, upgradeCall))
						return nil
					},
				),
			},
		},
	})
}

// /upgrade has no target version, so a version that is not the latest stored template is refused
// at plan time, as is a lower one - and neither reaches the service.
func TestConnectorStreamFactoryVersionRefusals(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig(`"2026.10.0"`)},
			{
				PreConfig:   func() { mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0", "2026.12.0"} },
				Config:      providerConfig + factoryConfig(`"2026.11.0"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)can only move to its latest version.*"2026.12.0"`),
			},
			{
				Config:      providerConfig + factoryConfig(`"2026.09.0"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Stream factory version cannot be lowered`),
			},
		},
	})
	assert.Zero(t, countCalls(mp, upgradeCall))
}

// Following the data source's latest: a newer template shows as an upgrade in the next plan.
func TestConnectorStreamFactoryTracksLatest(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	config := providerConfig + streamFactoryVersionsDataSource +
		factoryConfig("data.kaleido_platform_connector_template_versions.block_events.latest")

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr(factoryAddr, "version", "2026.10.0")},
			{
				PreConfig:          func() { mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"} },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: resource.TestCheckResourceAttr(factoryAddr, "version", "2026.11.0")},
		},
	})
}

// /deploy leaves an existing factory as it is, so creating the resource over a factory that is
// behind the requested version upgrades it.
func TestConnectorStreamFactoryAdoptsAndUpgrades(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	mp.connectorStreams.factories[testFactory] = &ConnectorStreamFactoryAPIModel{ID: "sf-existing", Name: testFactory}
	mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"}

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + factoryConfig(`"2026.11.0"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(factoryAddr, "id", "sf-existing"),
					resource.TestCheckResourceAttr(factoryAddr, "version", "2026.11.0"),
				),
			},
		},
	})
}

// A connector runtime that does not version stream factories: no version, no diff, and asking for
// one is refused at plan time with the reason.
func TestConnectorStreamFactoryUnversionedRuntime(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	mp.connectorStreams.templateVersions = nil

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", followFactory),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(factoryAddr, "version"),
					resource.TestCheckNoResourceAttr(stdStreamAddr, "stream_factory_version"),
				),
			},
			{
				Config:      providerConfig + factoryConfig(`"2026.10.0"`) + stdStreamConfig(profileDefault, "", followFactory),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`predates versioned stream factories`),
			},
		},
	})
}

// ─── Standard stream ─────────────────────────────────────────────────────────

// A stream that follows its factory's version is rebuilt in place, in the same apply that upgrades
// the factory - same ID, same event source position - and the next plan is empty.
func TestConnectorStandardStreamRebuiltWithFactory(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	config := providerConfig + streamFactoryVersionsDataSource +
		factoryConfig("data.kaleido_platform_connector_template_versions.block_events.latest") +
		stdStreamConfig(profileDefault, "", followFactory)
	var streamID string

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(stdStreamAddr, "stream_factory_version", "2026.10.0"),
					resource.TestCheckResourceAttrSet(stdStreamAddr, "stream_factory_id"),
					func(s *terraform.State) error {
						streamID = s.RootModule().Resources[stdStreamAddr].Primary.ID
						return nil
					},
				),
			},
			{
				PreConfig: func() { mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"} },
				Config:    config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(factoryAddr, "version", "2026.11.0"),
					resource.TestCheckResourceAttr(stdStreamAddr, "stream_factory_version", "2026.11.0"),
					func(s *terraform.State) error {
						assert.Equal(t, streamID, s.RootModule().Resources[stdStreamAddr].Primary.ID, "rebuilt in place")
						assert.Equal(t, 1, countCalls(mp, rebuildCall))
						assert.Equal(t, 1, countCalls(mp, deployCall), "only the create went through /deploy")
						st := mp.connectorStreams.streams[testStdStream]
						assert.Equal(t, map[string]any{"block": 1234}, st.Checkpoint)
						assert.Equal(t, map[string]any{"pollingInterval": "1s"}, st.EventSource["handler"].(map[string]any)["config"], "config kept")
						return nil
					},
				),
			},
			{Config: config, PlanOnly: true},
		},
	})
}

// The factory upgraded outside Terraform: refresh picks up its new version, and a stream that
// follows it is rebuilt.
func TestConnectorStandardStreamFollowsOutOfBandFactoryUpgrade(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	config := providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", followFactory)

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"}
					mp.connectorStreams.factories[testFactory].Version = "2026.11.0"
				},
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(factoryAddr, "version", "2026.11.0"),
					resource.TestCheckResourceAttr(stdStreamAddr, "stream_factory_version", "2026.11.0"),
				),
			},
		},
	})
	assert.Equal(t, 1, countCalls(mp, rebuildCall))
}

// A stream can only be built from its factory's current version, or the latest template the factory
// can be upgraded to: any other value is refused at plan time, naming what is available, and no
// rebuild is sent.
func TestConnectorStandardStreamVersionRefusedAtPlan(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", "")},
			{
				// Ahead of anything the connector stores
				Config:      providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", `"2026.11.0"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Stream factory version not available.*deployed\s+at\s+"2026.10.0"`),
			},
			{
				// Behind the deployed factory
				PreConfig:   func() { mp.connectorStreams.templateVersions = []string{"2026.09.0", "2026.10.0", "2026.11.0"} },
				Config:      providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", `"2026.09.0"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Stream factory version not available.*can\s+be\s+upgraded\s+to\s+"2026.11.0"`),
			},
		},
	})
	assert.Zero(t, countCalls(mp, rebuildCall))
}

// The check also applies when the stream is created: the factory comes from the standard stream
// template, and nothing is deployed.
func TestConnectorStandardStreamVersionRefusedOnCreate(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("")},
			{
				Config:      providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", `"2026.11.0"`),
				ExpectError: regexp.MustCompile(`Stream factory version not available`),
			},
		},
	})
	assert.Zero(t, countCalls(mp, deployCall))
}

// Creating the factory and the stream together, with the stream following the factory, passes the
// check even though the factory is not deployed yet.
func TestConnectorStandardStreamCreatedWithFactory(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + streamFactoryVersionsDataSource +
					factoryConfig("data.kaleido_platform_connector_template_versions.block_events.latest") +
					stdStreamConfig(profileDefault, "", followFactory),
				Check: resource.TestCheckResourceAttr(stdStreamAddr, "stream_factory_version", "2026.10.0"),
			},
		},
	})
}

// The factory resource's plan is not visible to the stream, so the latest template is accepted at
// plan time on the expectation the factory is upgraded to it. If it is not - here the factory is
// held - the apply fails after the rebuild, with the reason.
func TestConnectorStandardStreamLatestWithoutFactoryUpgrade(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", "")},
			{
				PreConfig:   func() { mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"} },
				Config:      providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", `"2026.11.0"`),
				ExpectError: regexp.MustCompile(`(?s)Stream not built from the requested factory version.*upgrade the factory first`),
			},
		},
	})
}

// Omitted, stream_factory_version is held: a factory upgrade does not rebuild the stream. When the
// stream is rebuilt for another reason - here a description change, which /deploy could not apply -
// it picks up the factory's current version without an inconsistent-result error.
func TestConnectorStandardStreamHeldUntilRebuilt(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", "")},
			{
				PreConfig: func() { mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"} },
				Config:    providerConfig + factoryConfig(`"2026.11.0"`) + stdStreamConfig(profileDefault, "", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(factoryAddr, "version", "2026.11.0"),
					resource.TestCheckResourceAttr(stdStreamAddr, "stream_factory_version", "2026.10.0"),
				),
			},
			{
				Config: providerConfig + factoryConfig(`"2026.11.0"`) + stdStreamConfig(profileDefault, "Blocks, rebuilt", ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(stdStreamAddr, "description", "Blocks, rebuilt"),
					resource.TestCheckResourceAttr(stdStreamAddr, "stream_factory_version", "2026.11.0"),
					func(*terraform.State) error {
						assert.Equal(t, "Blocks, rebuilt", *mp.connectorStreams.streams[testStdStream].Description)
						return nil
					},
				),
			},
		},
	})
	assert.Equal(t, 1, countCalls(mp, rebuildCall))
}

// Changing the config profile rebuilds the stream with the new profile's value. Before, the update
// went to /deploy, which refuses a stream that exists.
func TestConnectorStandardStreamConfigProfileChange(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", followFactory)},
			{
				Config: providerConfig + factoryConfig("") + stdStreamConfig(profileFast, "", followFactory),
				Check: func(*terraform.State) error {
					st := mp.connectorStreams.streams[testStdStream]
					assert.Equal(t, map[string]any{"pollingInterval": "100ms"}, st.EventSource["handler"].(map[string]any)["config"])
					return nil
				},
			},
		},
	})
	assert.Equal(t, 1, countCalls(mp, deployCall))
	assert.Equal(t, 1, countCalls(mp, rebuildCall))
}

// A description change is applied in place, keeping the stream's config.
func TestConnectorStandardStreamDescriptionChange(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", "")},
			{
				Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "Blocks, renamed", ""),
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

// A stream built through the factory's config mapping is rebuilt from its parameters alone - the
// engine refuses config alongside them.
func TestConnectorStandardStreamRebuildFromParameters(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", "")},
			{
				PreConfig: func() {
					st := mp.connectorStreams.streams[testStdStream]
					st.Parameters = json.RawMessage(`{"fromBlock":"latest"}`)
					mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.11.0"}
					mp.connectorStreams.factories[testFactory].Version = "2026.11.0"
				},
				Config: providerConfig + factoryConfig("") + stdStreamConfig(profileDefault, "", followFactory),
				Check:  resource.TestCheckResourceAttr(stdStreamAddr, "stream_factory_version", "2026.11.0"),
			},
		},
	})
	require.Len(t, mp.connectorStreams.rebuilds, 1)
	body := mp.connectorStreams.rebuilds[0]
	assert.Equal(t, map[string]any{"fromBlock": "latest"}, body["parameters"])
	_, hasConfig := body["eventSource"].(map[string]any)["handler"].(map[string]any)["config"]
	assert.False(t, hasConfig)
}

// Removing the config profile rebuilds the stream with its template's config, as deploying it
// without a profile would - not with the removed profile's value.
func TestConnectorStandardStreamConfigProfileRemoved(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileFast, "", "")},
			{
				Config: providerConfig + factoryConfig("") + stdStreamConfig("", "", ""),
				Check: func(*terraform.State) error {
					st := mp.connectorStreams.streams[testStdStream]
					assert.Equal(t, map[string]any{"pollingInterval": "5s"}, st.EventSource["handler"].(map[string]any)["config"])
					assert.Equal(t, map[string]any{"block": 1234}, st.Checkpoint, "position kept")
					return nil
				},
			},
			{Config: providerConfig + factoryConfig("") + stdStreamConfig("", "", ""), PlanOnly: true},
		},
	})
	assert.Equal(t, 1, countCalls(mp, deployCall))
	assert.Equal(t, 1, countCalls(mp, rebuildCall))
}

// A template that configures its stream through the factory's config mapping gives back its
// parameters, and no handler config alongside them.
func TestConnectorStandardStreamConfigProfileRemovedToParameters(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	mp.connectorStreams.templateParameters = json.RawMessage(`{"fromBlock":"latest"}`)

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + factoryConfig("") + stdStreamConfig(profileFast, "", "")},
			{Config: providerConfig + factoryConfig("") + stdStreamConfig("", "", "")},
		},
	})
	require.Len(t, mp.connectorStreams.rebuilds, 1)
	body := mp.connectorStreams.rebuilds[0]
	assert.Equal(t, map[string]any{"fromBlock": "latest"}, body["parameters"])
	_, hasConfig := body["eventSource"].(map[string]any)["handler"].(map[string]any)["config"]
	assert.False(t, hasConfig)
}

func streamFactoryVersionsConfig(name string) string {
	return fmt.Sprintf(`
data "kaleido_platform_connector_template_versions" "sf" {
  environment = "test-env"
  service     = "conn-svc"
  type        = "stream_factory"
  name        = %q
}
`, name)
}

// On a connector runtime that versions stream factories, the data source lists the versions.
func TestConnectorTemplateVersionsStreamFactory(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	mp.connectorStreams.templateVersions = []string{"2026.10.0", "2026.12.0"}

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{{
			Config: providerConfig + streamFactoryVersionsConfig(testFactory),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.kaleido_platform_connector_template_versions.sf", "latest", "2026.12.0"),
				resource.TestCheckResourceAttr("data.kaleido_platform_connector_template_versions.sf", "versions.#", "2"),
			),
		}},
	})
}

// On a connector runtime that does not version stream factories, the data source reads as no
// versions rather than failing, so configuration can read it whatever the runtime.
func TestConnectorTemplateVersionsUnversionedRuntime(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	mp.connectorStreams.templateVersions = nil

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{{
			Config: providerConfig + streamFactoryVersionsConfig(testFactory),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("data.kaleido_platform_connector_template_versions.sf", "latest"),
				resource.TestCheckResourceAttr("data.kaleido_platform_connector_template_versions.sf", "versions.#", "0"),
			),
		}},
	})
}

// A template that does not exist is still an error, whatever the runtime.
func TestConnectorTemplateVersionsUnknownTemplate(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	mp.connectorStreams.templateVersions = nil

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{{
			Config:      providerConfig + streamFactoryVersionsConfig("noSuchFactory"),
			ExpectError: regexp.MustCompile(`no stream_factory template named "noSuchFactory"`),
		}},
	})
}

func TestWithoutHandlerConfigBadJSON(t *testing.T) {
	var d diag.Diagnostics
	withoutHandlerConfig(json.RawMessage(`not json`), &d)
	assert.True(t, d.HasError())
}
