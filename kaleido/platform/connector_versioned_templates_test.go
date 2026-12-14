// Copyright © Kaleido, Inc. 2026

// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package platform

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/gorilla/mux"
	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/stretchr/testify/assert"
)

// A connector service's standard APIs and config types, versioned as connector-manager does it:
// /deploy and /upgrade on the metadata routes, forward only. A standard API can be deployed or
// upgraded to any stored version; a config type only to the latest. The metadata route for a config
// type returns the latest template, and the scoped config-types route what is deployed.

const (
	testStdAPI     = "evm"
	stdAPIAddr     = "kaleido_platform_connector_standard_api.evm"
	testConfigType = "evm.gasPricing"
	configTypeAddr = "kaleido_platform_connector_config_type.gas_pricing"
)

type mockConnectorTemplates struct {
	apiVersions        []string // ascending; the last is latest
	configTypeVersions []string
	// legacyRuntime ignores a requested standard API version, as a runtime that predates versioned
	// deploys does.
	legacyRuntime bool
	apis          map[string]*ConnectorStandardAPIAPIModel
	configTypes   map[string]*ConnectorConfigTypeAPIModel
	// Bodies of every standard API /upgrade, in order.
	apiUpgrades []map[string]any
}

func latestOf(vs []string) string { return vs[len(vs)-1] }

func (mp *mockPlatform) registerConnectorTemplateMocks() {
	m := &mockConnectorTemplates{
		apiVersions:        []string{"2026.09.0", "2026.11.0", "2026.12.0"},
		configTypeVersions: []string{"2026.09.0", "2026.12.0"},
		apis:               map[string]*ConnectorStandardAPIAPIModel{},
		configTypes:        map[string]*ConnectorConfigTypeAPIModel{},
	}
	mp.connectorTemplates = m
	reg := func(p, method string, h http.HandlerFunc) { mp.register(connSvcPrefix+p, method, h) }
	errBody := func(code, msg string) map[string]string { return map[string]string{"error": code + ": " + msg} }
	versions := func(vs []string) []ConnectorTemplateVersionAPIModel {
		out := []ConnectorTemplateVersionAPIModel{}
		for i := len(vs) - 1; i >= 0; i-- {
			out = append(out, ConnectorTemplateVersionAPIModel{Version: vs[i], Latest: i == len(vs)-1, Supported: true})
		}
		return out
	}
	setAPIVersion := func(a *ConnectorStandardAPIAPIModel, v string) {
		a.CurrentVersion = v
		a.Labels = map[string]string{connectorReferenceVersionLabel: v}
	}

	reg("/metadata/standard-apis/{api}/versions", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		mp.respond(res, versions(m.apiVersions), http.StatusOK)
	})
	reg("/metadata/standard-apis/{api}/deploy", http.MethodPost, func(res http.ResponseWriter, req *http.Request) {
		var in ConnectorStandardAPIDeployAPIModel
		mp.getBody(req, &in)
		v := in.Version
		if v == "" || m.legacyRuntime {
			v = latestOf(m.apiVersions)
		} else if !contains(m.apiVersions, v) {
			mp.respond(res, errBody("KA190142", "version not stored"), http.StatusBadRequest)
			return
		}
		a := &ConnectorStandardAPIAPIModel{ID: "wf-" + in.Name, Name: in.Name}
		setAPIVersion(a, v)
		m.apis[in.Name] = a
		mp.respond(res, a, http.StatusOK)
	})
	reg("/metadata/standard-apis/{api}/upgrade", http.MethodPost, func(res http.ResponseWriter, req *http.Request) {
		a := m.apis[mux.Vars(req)["api"]]
		var in map[string]any
		mp.getBody(req, &in)
		m.apiUpgrades = append(m.apiUpgrades, in)
		target, _ := in["version"].(string)
		if target == "" || m.legacyRuntime {
			target = latestOf(m.apiVersions)
		}
		if version.Must(version.NewVersion(target)).LessThan(version.Must(version.NewVersion(a.CurrentVersion))) {
			mp.respond(res, errBody("KA190159", "downgrade is not supported"), http.StatusConflict)
			return
		}
		setAPIVersion(a, target)
		mp.respond(res, a, http.StatusOK)
	})
	reg("/apis/{api}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		if a := m.apis[mux.Vars(req)["api"]]; a != nil {
			mp.respond(res, a, http.StatusOK)
			return
		}
		mp.respond(res, nil, http.StatusNotFound)
	})
	reg("/apis/{api}", http.MethodPatch, func(res http.ResponseWriter, req *http.Request) {
		mp.respond(res, m.apis[mux.Vars(req)["api"]], http.StatusOK)
	})
	reg("/apis/{api}", http.MethodDelete, func(res http.ResponseWriter, req *http.Request) {
		delete(m.apis, mux.Vars(req)["api"])
		mp.respond(res, nil, http.StatusNoContent)
	})

	reg("/metadata/config-types/{ct}/versions", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		mp.respond(res, versions(m.configTypeVersions), http.StatusOK)
	})
	reg("/metadata/config-types/{ct}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		// The latest template, whatever is deployed
		ct := mux.Vars(req)["ct"]
		mp.respond(res, &ConnectorConfigTypeAPIModel{Name: ct, Version: latestOf(m.configTypeVersions)}, http.StatusOK)
	})
	reg("/metadata/config-types/{ct}/deploy", http.MethodPost, func(res http.ResponseWriter, req *http.Request) {
		ct := mux.Vars(req)["ct"]
		if existing := m.configTypes[ct]; existing != nil {
			mp.respond(res, existing, http.StatusOK) // deploy leaves an existing config type alone
			return
		}
		m.configTypes[ct] = &ConnectorConfigTypeAPIModel{ID: "fct-" + ct, Name: ct, Version: latestOf(m.configTypeVersions)}
		mp.respond(res, m.configTypes[ct], http.StatusOK)
	})
	reg("/metadata/config-types/{ct}/upgrade", http.MethodPost, func(res http.ResponseWriter, req *http.Request) {
		c := m.configTypes[mux.Vars(req)["ct"]]
		if c == nil {
			mp.respond(res, errBody("KA190145", "config type not deployed"), http.StatusNotFound)
			return
		}
		c.Version = latestOf(m.configTypeVersions)
		mp.respond(res, c, http.StatusOK)
	})
	reg("/config-types/{ct}", http.MethodGet, func(res http.ResponseWriter, req *http.Request) {
		if c := m.configTypes[mux.Vars(req)["ct"]]; c != nil {
			mp.respond(res, c, http.StatusOK)
			return
		}
		mp.respond(res, nil, http.StatusNotFound)
	})
}

func stdAPIConfig(versionExpr, description string) string {
	extra := ""
	if versionExpr != "" {
		extra += "  version = " + versionExpr + "\n"
	}
	if description != "" {
		extra += fmt.Sprintf("  description = %q\n", description)
	}
	return fmt.Sprintf(`
resource "kaleido_platform_connector_standard_api" "evm" {
  environment        = "test-env"
  service            = "conn-svc"
  name               = "evm"
  flow_type_bindings = { submission = "submission", query = "query" }
%s}
`, extra)
}

func configTypeConfig(versionExpr string) string {
	extra := ""
	if versionExpr != "" {
		extra = "  version = " + versionExpr + "\n"
	}
	return fmt.Sprintf(`
resource "kaleido_platform_connector_config_type" "gas_pricing" {
  environment = "test-env"
  service     = "conn-svc"
  name        = "evm.gasPricing"
%s}
`, extra)
}

// A standard API deployed at a pinned version is upgraded in place when the pin is raised, and an
// omitted version deploys the latest and then holds it while newer versions are stored.
func TestConnectorStandardAPIPinnedThenRaised(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	m := mp.connectorTemplates

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + stdAPIConfig(`"2026.09.0"`, ""),
				Check:  resource.TestCheckResourceAttr(stdAPIAddr, "version", "2026.09.0"),
			},
			{
				Config: providerConfig + stdAPIConfig(`"2026.11.0"`, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(stdAPIAddr, "version", "2026.11.0"),
					resource.TestCheckResourceAttr(stdAPIAddr, "id", "wf-evm"),
					func(*terraform.State) error {
						assert.Equal(t, "2026.11.0", m.apis[testStdAPI].CurrentVersion)
						return nil
					},
				),
			},
			{
				Config:   providerConfig + stdAPIConfig(`"2026.09.0"`, ""),
				PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Standard API version cannot be\s+lowered`),
			},
		},
	})
	assert.Equal(t, []map[string]any{{"version": "2026.11.0"}}, m.apiUpgrades)
}

// Left out, version deploys the latest and then holds it: a description change sends the held
// version, never an empty body the connector would read as "upgrade to latest".
func TestConnectorStandardAPIHeld(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	m := mp.connectorTemplates
	m.apiVersions = []string{"2026.09.0", "2026.11.0"}

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + stdAPIConfig("", ""),
				Check:  resource.TestCheckResourceAttr(stdAPIAddr, "version", "2026.11.0"),
			},
			{
				PreConfig: func() { m.apiVersions = append(m.apiVersions, "2026.12.0") },
				Config:    providerConfig + stdAPIConfig("", ""),
				PlanOnly:  true,
			},
			{
				Config: providerConfig + stdAPIConfig("", "EVM, renamed"),
				Check:  resource.TestCheckResourceAttr(stdAPIAddr, "version", "2026.11.0"),
			},
		},
	})
	assert.Equal(t, []map[string]any{{"version": "2026.11.0"}}, m.apiUpgrades)
	assert.Equal(t, 1, countCalls(mp, "PATCH "+connSvcPrefix+"/apis/{api}"))
}

// A runtime that deploys the latest whatever is asked for is reported, not silently recorded.
func TestConnectorStandardAPILegacyRuntimeVersionMismatch(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	mp.connectorTemplates.legacyRuntime = true

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{{
			Config:      providerConfig + stdAPIConfig(`"2026.09.0"`, ""),
			ExpectError: regexp.MustCompile(`(?s)Standard API version\s+mismatch`),
		}},
	})
}

// A config type found behind the latest is upgraded when version is set to the latest, keeping its
// ID. The deployed version is read from the config type itself, not from the template.
func TestConnectorConfigTypeHeldThenUpgraded(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	m := mp.connectorTemplates
	// Deployed by an earlier release
	m.configTypes[testConfigType] = &ConnectorConfigTypeAPIModel{ID: "fct-old", Name: testConfigType, Version: "2026.09.0"}

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + configTypeConfig(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(configTypeAddr, "version", "2026.09.0"),
					resource.TestCheckResourceAttr(configTypeAddr, "current_version", "2026.09.0"),
				),
			},
			{Config: providerConfig + configTypeConfig(""), PlanOnly: true},
			{
				Config: providerConfig + configTypeConfig(`"2026.12.0"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(configTypeAddr, "version", "2026.12.0"),
					resource.TestCheckResourceAttr(configTypeAddr, "id", "fct-old"),
				),
			},
			{Config: providerConfig + configTypeConfig(`"2026.12.0"`), PlanOnly: true},
		},
	})
	assert.Equal(t, 1, countCalls(mp, "POST "+connSvcPrefix+"/metadata/config-types/{ct}/upgrade"))
}

// Created with version set, a config type an earlier release left behind is moved forward.
func TestConnectorConfigTypeCreatedAtLatest(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	m := mp.connectorTemplates
	m.configTypes[testConfigType] = &ConnectorConfigTypeAPIModel{ID: "fct-old", Name: testConfigType, Version: "2026.09.0"}

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{{
			Config: providerConfig + configTypeConfig(`"2026.12.0"`),
			Check:  resource.TestCheckResourceAttr(configTypeAddr, "version", "2026.12.0"),
		}},
	})
}

// A config type can only move to the latest, and never back.
func TestConnectorConfigTypeVersionRefusals(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()
	m := mp.connectorTemplates
	m.configTypeVersions = []string{"2026.09.0", "2026.11.0", "2026.12.0"}
	m.configTypes[testConfigType] = &ConnectorConfigTypeAPIModel{ID: "fct-old", Name: testConfigType, Version: "2026.11.0"}

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{Config: providerConfig + configTypeConfig("")},
			{
				Config:   providerConfig + configTypeConfig(`"2026.09.0"`),
				PlanOnly: true, ExpectError: regexp.MustCompile(`(?s)Config type version cannot be\s+lowered`),
			},
			{
				PreConfig: func() { m.configTypeVersions = append(m.configTypeVersions, "2027.01.0") },
				Config:    providerConfig + configTypeConfig(`"2026.12.0"`),
				PlanOnly:  true, ExpectError: regexp.MustCompile(`(?s)can only move to its latest version.*2027\.01\.0`),
			},
		},
	})
	assert.Equal(t, 0, countCalls(mp, "POST "+connSvcPrefix+"/metadata/config-types/{ct}/upgrade"))
}

func contains(vs []string, v string) bool {
	for _, x := range vs {
		if x == v {
			return true
		}
	}
	return false
}
