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
	"net/http"
	"regexp"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/kaleido-io/terraform-provider-kaleido/kaleido/kaleidobase"
	"github.com/stretchr/testify/assert"

	_ "embed"
)

var business_hub_pack_step1 = `
resource "kaleido_platform_business_hub_pack" "test_pack" {
  environment = "test-env"
  service = "test-service"
  name = "test-pack"
  version = "1.0.0"
}
`

var business_hub_pack_step2 = `
resource "kaleido_platform_business_hub_pack" "test_pack" {
  environment = "test-env"
  service = "test-service"
  name = "test-pack"
  version = "1.1.0"
}
`

func TestBusinessHubPack1(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer func() {
		mp.checkClearCalls([]string{
			// install, once the hub lists the version: it does on the second ask
			"GET /endpoint/{env}/{service}/rest/api/v1/config",
			"GET /endpoint/{env}/{service}/rest/api/v1/config",
			"POST /endpoint/{env}/{service}/rest/api/v1/packs",
			"GET /endpoint/{env}/{service}/rest/api/v1/packs/{pack}",
			// upgrade
			"GET /endpoint/{env}/{service}/rest/api/v1/packs/{pack}",
			"GET /endpoint/{env}/{service}/rest/api/v1/config",
			"PUT /endpoint/{env}/{service}/rest/api/v1/packs/{pack}",
			"GET /endpoint/{env}/{service}/rest/api/v1/packs/{pack}",
			// uninstall
			"DELETE /endpoint/{env}/{service}/rest/api/v1/packs/{pack}",
			"GET /endpoint/{env}/{service}/rest/api/v1/packs/{pack}",
		})
		mp.server.Close()
	}()

	// The hub lists a published version only after it has next read its registry
	// namespace: here, from the second time it is asked.
	mp.businessHubAvailablePacks = map[string]string{"test-pack": "1.0.0"}
	mp.businessHubConfigCallsBeforeListed = 1
	initialDelay := kaleidobase.Retry.InitialDelay
	kaleidobase.Retry.InitialDelay = 10 * time.Millisecond
	defer func() { kaleidobase.Retry.InitialDelay = initialDelay }()

	business_hub_pack_resource := "kaleido_platform_business_hub_pack.test_pack"
	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: providerConfig + business_hub_pack_step1,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(business_hub_pack_resource, "id", "test-pack"),
					resource.TestCheckResourceAttr(business_hub_pack_resource, "name", "test-pack"),
					resource.TestCheckResourceAttr(business_hub_pack_resource, "version", "1.0.0"),
					resource.TestCheckResourceAttr(business_hub_pack_resource, "urn", "urn:kld:pack=test-pack"),
					resource.TestCheckResourceAttrSet(business_hub_pack_resource, "created"),
					resource.TestCheckResourceAttrSet(business_hub_pack_resource, "updated"),
				),
			},
			{
				PreConfig: func() {
					mp.businessHubAvailablePacks["test-pack"] = "1.1.0"
				},
				Config: providerConfig + business_hub_pack_step2,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(business_hub_pack_resource, "version", "1.1.0"),
					func(s *terraform.State) error {
						assert.Equal(t, "1.1.0", mp.businessHubPacks["test-pack"].Version, "a changed version upgrades the installed pack in place")
						return nil
					},
				),
			},
		},
	})

	assert.Empty(t, mp.businessHubPacks, "destroying the resource uninstalls the pack")
}

func TestBusinessHubPackVersionNeverAvailable(t *testing.T) {
	mp, providerConfig := testSetup(t)
	defer mp.server.Close()

	// Nothing is published, so the hub never lists the version
	timeout := businessHubPackAvailableTimeout
	businessHubPackAvailableTimeout = 100 * time.Millisecond
	defer func() { businessHubPackAvailableTimeout = timeout }()
	initialDelay := kaleidobase.Retry.InitialDelay
	kaleidobase.Retry.InitialDelay = 10 * time.Millisecond
	defer func() { kaleidobase.Retry.InitialDelay = initialDelay }()

	resource.Test(t, resource.TestCase{
		IsUnitTest:               true,
		ProtoV6ProviderFactories: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config:      providerConfig + business_hub_pack_step1,
				ExpectError: regexp.MustCompile("Pack version not available in the Business Hub"),
			},
		},
	})

	assert.NotContains(t, mp.calls, "POST /endpoint/{env}/{service}/rest/api/v1/packs", "a version the hub does not list is never installed")
	assert.Empty(t, mp.businessHubPacks)
}

func (mp *mockPlatform) getBusinessHubConfig(res http.ResponseWriter, req *http.Request) {
	config := BusinessHubConfigAPIModel{AvailablePacks: []BusinessHubAvailablePackAPIModel{}}
	if mp.businessHubConfigCallsBeforeListed > 0 {
		mp.businessHubConfigCallsBeforeListed--
	} else {
		for name, version := range mp.businessHubAvailablePacks {
			config.AvailablePacks = append(config.AvailablePacks, BusinessHubAvailablePackAPIModel{Pack: name, Version: version})
		}
	}
	mp.respond(res, &config, http.StatusOK)
}

func (mp *mockPlatform) postBusinessHubPack(res http.ResponseWriter, req *http.Request) {
	var install BusinessHubPackInstallAPIModel
	mp.getBody(req, &install)
	if mp.businessHubAvailablePacks[install.Name] != install.Version {
		mp.respond(res, nil, http.StatusBadRequest)
		return
	}
	if mp.businessHubPacks[install.Name] != nil {
		mp.respond(res, nil, http.StatusConflict)
		return
	}
	now := time.Now().UTC()
	pack := &BusinessHubPackAPIModel{
		URN:     "urn:kld:pack=" + install.Name,
		Name:    install.Name,
		Version: install.Version,
		Created: &now,
		Updated: &now,
	}
	mp.businessHubPacks[install.Name] = pack
	mp.respond(res, pack, http.StatusCreated)
}

func (mp *mockPlatform) getBusinessHubPack(res http.ResponseWriter, req *http.Request) {
	pack := mp.businessHubPacks[mux.Vars(req)["pack"]]
	if pack == nil {
		mp.respond(res, nil, 404)
		return
	}
	mp.respond(res, pack, http.StatusOK)
}

func (mp *mockPlatform) putBusinessHubPack(res http.ResponseWriter, req *http.Request) {
	pack := mp.businessHubPacks[mux.Vars(req)["pack"]]
	if pack == nil {
		mp.respond(res, nil, 404)
		return
	}
	var upgrade BusinessHubPackUpgradeAPIModel
	mp.getBody(req, &upgrade)
	if mp.businessHubAvailablePacks[pack.Name] != upgrade.Version {
		mp.respond(res, nil, http.StatusBadRequest)
		return
	}
	now := time.Now().UTC()
	pack.Version = upgrade.Version
	pack.Updated = &now
	mp.respond(res, pack, http.StatusOK)
}

func (mp *mockPlatform) deleteBusinessHubPack(res http.ResponseWriter, req *http.Request) {
	name := mux.Vars(req)["pack"]
	if mp.businessHubPacks[name] == nil {
		mp.respond(res, nil, 404)
		return
	}
	delete(mp.businessHubPacks, name)
	mp.respond(res, nil, http.StatusNoContent)
}
