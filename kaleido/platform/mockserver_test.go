// Copyright © Kaleido, Inc. 2024-2025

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
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/assert"
	"gopkg.in/yaml.v3"
)

type mockPlatform struct {
	t                           *testing.T
	lock                        sync.Mutex
	router                      *mux.Router
	server                      *httptest.Server
	environments                map[string]*EnvironmentAPIModel
	environmentVersions         *EnvironmentVersionsAPIModel // served for every environment
	runtimes                    map[string]*RuntimeAPIModel
	services                    map[string]*ServiceAPIModel
	networks                    map[string]*NetworkAPIModel
	stacks                      map[string]*StacksAPIModel
	connectors                  map[string]*ConnectorAPIModel
	networkinitdatas            map[string]*NetworkInitData
	kmsWallets                  map[string]*KMSWalletAPIModel
	arsNamespaces               map[string]*ARSNamespaceAPIModel
	arsFiles                    map[string]*ARSFileTagAPIModel
	arsRepos                    map[string]*ARSFileRepositoryAPIModel // env/service/ns/name
	kmsKeys                     map[string]*KMSKeyAPIModel
	kmsKeysByID                 map[string]*KMSKeyAPIModel // env/service/id for global /keys/{id}
	cmsBuilds                   map[string]*CMSBuildAPIModel
	cmsActions                  map[string]CMSActionAPIBaseAccessor
	amsTasks                    map[string]*AMSTaskAPIModel
	amsTaskVersions             map[string]map[string]interface{}
	amsPolicies                 map[string]*AMSPolicyAPIModel
	amsPolicyVersions           map[string]*AMSPolicyVersionAPIModel
	amsDMUpserts                map[string]map[string]interface{}
	amsFFListeners              map[string]*AMSFFListenerAPIModel
	amsDMListeners              map[string]*AMSDMListenerAPIModel
	amsVariableSets             map[string]*AMSVariableSetAPIModel
	amsCollections              map[string]*AMSCollectionAPIModel
	groups                      map[string]*GroupAPIModel
	users                       map[string]*UserAPIModel
	groupMembers                map[string][]*GroupMembershipAPIModel
	ffsNode                     *FireFlyStatusNodeAPIModel
	ffsOrg                      *FireFlyStatusOrgAPIModel
	calls                       []string
	applications                map[string]*ApplicationAPIModel
	apiKeys                     map[string]*APIKeyAPIModel
	serviceAccess               map[string]*ServiceAccessAPIModel
	serviceAccessPolicies       map[string]*ServiceAccessPolicyAPIModel
	accountAccessPolicies       map[string]*AccountAccessPolicyAPIModel
	stackAccess                 map[string]*StackAccessAPIModel
	wmsWallets                  map[string]*WMSWalletAPIModel
	wmsAssets                   map[string]*WMSAssetAPIModel
	wmsAssetIcons               map[string]*struct{}
	wmsAccounts                 map[string]*WMSAccountAPIModel
	policyIdentities            map[string]*PolicyIdentityAPIModel
	pmsIdentityLists            map[string]*PMSIdentityListAPIModel
	pmsIdentityListVersions     map[string]map[string]*PMSIdentityListVersionAPIModel
	pmsPolicies                 map[string]*PMSPolicyAPIModel
	pmsPolicyVersions           map[string]map[string]*PMSPolicyVersionAPIModel
	pmsPolicyMatchers           map[string]*PMSPolicyMatcherAPIModel
	pmsEvidenceSourceBindings   map[string]*PMSEvidenceSourceBindingAPIModel
	pmsEvidenceSources          map[string]*PMSEvidenceSourceAPIModel
	pmsOutputFormatters         map[string]*PMSOutputFormatterAPIModel
	pmsOutputFormatterBindings  map[string]*PMSOutputFormatterBindingAPIModel
	pmsIdentityListBindings     map[string]*PMSIdentityListBindingAPIModel
	pmsPatchBodies              []map[string]interface{}
	expectIdentityController    string
	expectKeyURI                string
	wfeWorkflows                map[string]*WFEWorkflowAPIModel
	wfeWorkflowVersions         map[string]map[string]*WFEWorkflowVersionAPIModel
	wfeStreams                  map[string]*WFEStreamAPIModel
	wfeStreamFactories          map[string]*WFEStreamFactoryAPIModel
	fireflyContractListeners    map[string]*FireFlyContractListenerAPIModel
	fireflySubscriptions        map[string]*FireFlySubscriptionAPIModel
	connectorFlowConfigBindings map[string]*ConnectorFlowConfigBindingAPIModel
	cantonParties               map[string]*CantonPartyAPIModel
	connectorFlows              map[string]*ConnectorFlowAPIModel
	// The latest stored template version; every catalogue version at or below it is stored
	// and deployable. See connectorFlowCatalogue in connector_flow_test.go.
	connectorFlowTemplateVersion string
	// Simulates a connector runtime that predates version-aware deploy/upgrade: it ignores
	// `version`, drops bindings on a same-version /upgrade, and fails on a null binding.
	connectorFlowLegacyRuntime bool
	// Raw JSON bodies of every /deploy and /upgrade, in order, for asserting what was sent.
	connectorFlowRequests []map[string]interface{}
	// Stored versions below this are reported supported: false. Empty means no floor.
	connectorFlowMinimumSupportedVersion string
	// See connector_stream_factory_test.go
	connectorStreams   *mockConnectorStreams
	connectorTemplates *mockConnectorTemplates
}

func startMockPlatformServer(t *testing.T) *mockPlatform {
	mp := &mockPlatform{
		t:                            t,
		environments:                 make(map[string]*EnvironmentAPIModel),
		runtimes:                     make(map[string]*RuntimeAPIModel),
		services:                     make(map[string]*ServiceAPIModel),
		networks:                     make(map[string]*NetworkAPIModel),
		stacks:                       make(map[string]*StacksAPIModel),
		connectors:                   make(map[string]*ConnectorAPIModel),
		networkinitdatas:             make(map[string]*NetworkInitData),
		kmsWallets:                   make(map[string]*KMSWalletAPIModel),
		arsNamespaces:                make(map[string]*ARSNamespaceAPIModel),
		arsFiles:                     make(map[string]*ARSFileTagAPIModel),
		arsRepos:                     make(map[string]*ARSFileRepositoryAPIModel),
		kmsKeys:                      make(map[string]*KMSKeyAPIModel),
		kmsKeysByID:                  make(map[string]*KMSKeyAPIModel),
		cmsBuilds:                    make(map[string]*CMSBuildAPIModel),
		cmsActions:                   make(map[string]CMSActionAPIBaseAccessor),
		amsTasks:                     make(map[string]*AMSTaskAPIModel),
		amsTaskVersions:              make(map[string]map[string]interface{}),
		amsPolicies:                  make(map[string]*AMSPolicyAPIModel),
		amsPolicyVersions:            make(map[string]*AMSPolicyVersionAPIModel),
		amsDMUpserts:                 make(map[string]map[string]interface{}),
		amsFFListeners:               make(map[string]*AMSFFListenerAPIModel),
		amsDMListeners:               make(map[string]*AMSDMListenerAPIModel),
		amsVariableSets:              make(map[string]*AMSVariableSetAPIModel),
		amsCollections:               make(map[string]*AMSCollectionAPIModel),
		groups:                       make(map[string]*GroupAPIModel),
		users:                        make(map[string]*UserAPIModel),
		groupMembers:                 make(map[string][]*GroupMembershipAPIModel),
		applications:                 make(map[string]*ApplicationAPIModel),
		serviceAccess:                make(map[string]*ServiceAccessAPIModel),
		serviceAccessPolicies:        make(map[string]*ServiceAccessPolicyAPIModel),
		accountAccessPolicies:        make(map[string]*AccountAccessPolicyAPIModel),
		stackAccess:                  make(map[string]*StackAccessAPIModel),
		apiKeys:                      make(map[string]*APIKeyAPIModel),
		wmsWallets:                   make(map[string]*WMSWalletAPIModel),
		wmsAssets:                    make(map[string]*WMSAssetAPIModel),
		wmsAssetIcons:                make(map[string]*struct{}),
		wmsAccounts:                  make(map[string]*WMSAccountAPIModel),
		policyIdentities:             make(map[string]*PolicyIdentityAPIModel),
		pmsIdentityLists:             make(map[string]*PMSIdentityListAPIModel),
		pmsIdentityListVersions:      make(map[string]map[string]*PMSIdentityListVersionAPIModel),
		pmsPolicies:                  make(map[string]*PMSPolicyAPIModel),
		pmsPolicyVersions:            make(map[string]map[string]*PMSPolicyVersionAPIModel),
		pmsPolicyMatchers:            make(map[string]*PMSPolicyMatcherAPIModel),
		pmsEvidenceSourceBindings:    make(map[string]*PMSEvidenceSourceBindingAPIModel),
		pmsEvidenceSources:           make(map[string]*PMSEvidenceSourceAPIModel),
		pmsOutputFormatters:          make(map[string]*PMSOutputFormatterAPIModel),
		pmsOutputFormatterBindings:   make(map[string]*PMSOutputFormatterBindingAPIModel),
		pmsIdentityListBindings:      make(map[string]*PMSIdentityListBindingAPIModel),
		wfeWorkflows:                 make(map[string]*WFEWorkflowAPIModel),
		wfeWorkflowVersions:          make(map[string]map[string]*WFEWorkflowVersionAPIModel),
		wfeStreams:                   make(map[string]*WFEStreamAPIModel),
		wfeStreamFactories:           make(map[string]*WFEStreamFactoryAPIModel),
		fireflyContractListeners:     make(map[string]*FireFlyContractListenerAPIModel),
		fireflySubscriptions:         make(map[string]*FireFlySubscriptionAPIModel),
		cantonParties:                make(map[string]*CantonPartyAPIModel),
		connectorFlows:               make(map[string]*ConnectorFlowAPIModel),
		connectorFlowTemplateVersion: "2026.03.0",
		router:                       mux.NewRouter(),
		calls:                        []string{},
	}

	// Before the WFE stream routes, which share their paths: see connector_stream_factory_test.go
	mp.registerConnectorStreamMocks()
	// See connector_versioned_templates_test.go
	mp.registerConnectorTemplateMocks()

	// See account_test.go
	mp.register("/api/v1/self/identity", http.MethodGet, mp.getSelfIdentity)

	// See environment_test.go
	mp.register("/api/v1/environments", http.MethodPost, mp.postEnvironment)
	mp.register("/api/v1/environments/{env}", http.MethodGet, mp.getEnvironment)
	mp.register("/api/v1/environments/{env}", http.MethodPut, mp.putEnvironment)
	mp.register("/api/v1/environments/{env}", http.MethodDelete, mp.deleteEnvironment)

	// See environment_versions_datasource_test.go
	mp.register("/api/v1/environments/{env}/versions", http.MethodGet, mp.getEnvironmentVersions)

	// See runtime_test.go
	mp.register("/api/v1/environments/{env}/runtimes", http.MethodPost, mp.postRuntime)
	mp.register("/api/v1/environments/{env}/runtimes/{runtime}", http.MethodGet, mp.getRuntime)
	mp.register("/api/v1/environments/{env}/runtimes/{runtime}", http.MethodPut, mp.putRuntime)
	mp.register("/api/v1/environments/{env}/runtimes/{runtime}", http.MethodDelete, mp.deleteRuntime)

	// See service_test.go
	mp.register("/api/v1/environments/{env}/services", http.MethodPost, mp.postService)
	mp.register("/api/v1/environments/{env}/services/{service}", http.MethodGet, mp.getService)
	mp.register("/api/v1/environments/{env}/services/{service}", http.MethodPut, mp.putService)
	mp.register("/api/v1/environments/{env}/services/{service}", http.MethodDelete, mp.deleteService)

	// See network_test.go
	mp.register("/api/v1/environments/{env}/networks", http.MethodPost, mp.postNetwork)
	mp.register("/api/v1/environments/{env}/networks/{network}", http.MethodGet, mp.getNetwork)
	mp.register("/api/v1/environments/{env}/networks/{network}", http.MethodPut, mp.putNetwork)
	mp.register("/api/v1/environments/{env}/networks/{network}", http.MethodDelete, mp.deleteNetwork)

	// See network_connector_test.go
	mp.register("/api/v1/environments/{env}/networks/{net}/connectors", http.MethodPost, mp.postConnector)
	mp.register("/api/v1/environments/{env}/networks/{net}/connectors/{connector}", http.MethodGet, mp.getConnector)
	mp.register("/api/v1/environments/{env}/networks/{net}/connectors/{connector}", http.MethodPut, mp.putConnector)
	mp.register("/api/v1/environments/{env}/networks/{net}/connectors/{connector}", http.MethodDelete, mp.deleteConnector)

	// See network_bootstrap_test.go
	mp.register("/api/v1/environments/{env}/networks/{network}/initdata", http.MethodGet, mp.getNetworkInitData)

	// See kms_wallet.go and wms_wallet.go (shared wallet API paths)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets", http.MethodPost, mp.postWallet)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}", http.MethodGet, mp.getWallet)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}", http.MethodPatch, mp.patchWallet)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}", http.MethodDelete, mp.deleteWallet)

	// See artifact_registry_namespace.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces", http.MethodPost, mp.postARSNamespace)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}", http.MethodGet, mp.getARSNamespace)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}", http.MethodDelete, mp.deleteARSNamespace)

	// See ars_file_tag_test.go - greedy {name:.+} backtracks to the last colon,
	// matching the route shape of the real Artifact Registry API
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}/files/{name:.+}:{tag}", http.MethodPost, mp.postARSFile)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}/files/{name:.+}:{tag}", http.MethodGet, mp.getARSFile)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}/files/{name:.+}:{tag}", http.MethodDelete, mp.deleteARSFile)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}/files/{name:.+}", http.MethodDelete, mp.deleteARSFileRepository)

	// See ars_file_repository_test.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}/repositories", http.MethodPost, mp.postARSFileRepository)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/namespaces/{ns}/repositories/{name:.+}", http.MethodGet, mp.getARSFileRepository)

	// See kms_key.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}/keys", http.MethodPut, mp.putKMSKey)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}/keys/{key}", http.MethodGet, mp.getKMSKey)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}/keys/{key}", http.MethodPatch, mp.patchKMSKey)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}/keys/{key}", http.MethodDelete, mp.deleteKMSKey)
	// Global by-ID routes used for folder-key delete confirmation
	mp.register("/endpoint/{env}/{service}/rest/api/v1/keys/{key}", http.MethodGet, mp.getKMSKeyByID)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/keys/{key}", http.MethodPatch, mp.patchKMSKeyByID)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/keys/{key}", http.MethodDelete, mp.deleteKMSKeyByID)

	// See cms_build.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/builds", http.MethodPost, mp.postCMSBuild)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/builds/{build}", http.MethodGet, mp.getCMSBuild)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/builds/{build}", http.MethodPatch, mp.patchCMSBuild)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/builds/{build}", http.MethodDelete, mp.deleteCMSBuild)

	// See cms_actions_base.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/actions", http.MethodPost, mp.postCMSAction)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/actions/{action}", http.MethodGet, mp.getCMSAction)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/actions/{action}", http.MethodPatch, mp.patchCMSAction)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/actions/{action}", http.MethodDelete, mp.deleteCMSAction)

	// See ams_task.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/tasks/{task}", http.MethodGet, mp.getAMSTask)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/tasks/{task}", http.MethodPut, mp.putAMSTask)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/tasks/{task}/versions", http.MethodPost, mp.postAMSTaskVersion)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/tasks/{task}", http.MethodPatch, mp.patchAMSTask)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/tasks/{task}", http.MethodDelete, mp.deleteAMSTask)

	// See ams_policy.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/policies/{policy}", http.MethodGet, mp.getAMSPolicy)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/policies/{policy}", http.MethodPut, mp.putAMSPolicy)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/policies/{policy}/versions", http.MethodPost, mp.postAMSPolicyVersion)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/policies/{policy}", http.MethodPatch, mp.patchAMSPolicy)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/policies/{policy}", http.MethodDelete, mp.deleteAMSPolicy)

	// See ams_dmupsert.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/bulk/datamodel", http.MethodPut, mp.putAMSDMUpsert)

	// See ams_fflistener.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/listeners/firefly/{listener}", http.MethodGet, mp.getAMSFFListener)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/listeners/firefly/{listener}", http.MethodPut, mp.putAMSFFListener)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/listeners/firefly/{listener}", http.MethodDelete, mp.deleteAMSFFListener)

	// See ams_dmlistener.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/listeners/datamodel/{listener}", http.MethodGet, mp.getAMSDMListener)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/listeners/datamodel/{listener}", http.MethodPut, mp.putAMSDMListener)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/listeners/datamodel/{listener}", http.MethodDelete, mp.deleteAMSDMListener)

	// See ams_dmlistener.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/variable-sets/{variable-set}", http.MethodGet, mp.getAMSVariableSet)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/variable-sets/{variable-set}", http.MethodPut, mp.putAMSVariableSet)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/variable-sets/{variable-set}", http.MethodDelete, mp.deleteAMSVariableSet)

	// See ams_collection.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/collections/{collection}", http.MethodGet, mp.getAMSCollection)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/collections/{collection}", http.MethodPut, mp.putAMSCollection)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/collections/{collection}", http.MethodDelete, mp.deleteAMSCollection)

	// See firefly_registration.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/network/nodes/self", http.MethodPost, mp.postFireFlyRegistrationNode)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/network/organizations/self", http.MethodPost, mp.postFireFlyRegistrationOrg)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/status", http.MethodGet, mp.getFireFlyStatus)

	// See wms_wallet.go (PUT only; other methods use shared handlers above)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/wallets/{wallet}", http.MethodPut, mp.putWMSWallet)

	// See wms_asset.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}", http.MethodGet, mp.getWMSAsset)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}", http.MethodPut, mp.putWMSAsset)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}", http.MethodDelete, mp.deleteWMSAsset)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets", http.MethodPost, mp.postWMSAsset)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}", http.MethodPatch, mp.patchWMSAsset)

	// See wms_asset_icon.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}/icon", http.MethodGet, mp.getWMSAssetIcon)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}/icon", http.MethodPost, mp.postWMSAssetIcon)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}/icon", http.MethodDelete, mp.deleteWMSAssetIcon)

	// See wms_account.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/assets/{asset}/connect/{wallet}", http.MethodPost, mp.connectWMSAccount)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/accounts/{account}", http.MethodGet, mp.getWMSAccount)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/accounts/{account}", http.MethodDelete, mp.deleteWMSAccount)

	// See policy_identity.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identities", http.MethodPost, mp.postPolicyIdentity)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identities/{identity}", http.MethodGet, mp.getPolicyIdentity)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identities/{identity}", http.MethodDelete, mp.deletePolicyIdentity)

	// See pms_identity_list.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identity-lists/{identityList}", http.MethodPut, mp.putPMSIdentityList)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identity-lists/{identityList}", http.MethodGet, mp.getPMSIdentityList)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identity-lists/{identityList}", http.MethodPatch, mp.patchPMSIdentityList)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identity-lists/{identityList}", http.MethodDelete, mp.deletePMSIdentityList)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identity-lists/{identityList}/versions", http.MethodPost, mp.postPMSIdentityListVersion)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/identity-lists/{identityList}/versions", http.MethodGet, mp.getPMSIdentityListVersions)

	// See pms_policy.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}", http.MethodPut, mp.putPMSPolicy)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}", http.MethodGet, mp.getPMSPolicy)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}", http.MethodPatch, mp.patchPMSPolicy)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}", http.MethodDelete, mp.deletePMSPolicy)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/versions", http.MethodPost, mp.postPMSPolicyVersion)

	// See pms_policy_version.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/versions/{version}", http.MethodGet, mp.getPMSPolicyVersion)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/versions/{version}", http.MethodPatch, mp.patchPMSPolicyVersion)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/versions/{version}", http.MethodDelete, mp.deletePMSPolicyVersion)

	// See pms_policy_matcher.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/matchers", http.MethodPost, mp.postPMSPolicyMatcher)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/matchers/{matcher}", http.MethodGet, mp.getPMSPolicyMatcher)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/matchers/{matcher}", http.MethodPatch, mp.patchPMSPolicyMatcher)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/matchers/{matcher}", http.MethodDelete, mp.deletePMSPolicyMatcher)

	// See pms_evidence_source.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/evidence-sources", http.MethodPost, mp.postPMSEvidenceSource)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/evidence-sources/{evidenceSource}", http.MethodGet, mp.getPMSEvidenceSource)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/evidence-sources/{evidenceSource}", http.MethodPatch, mp.patchPMSEvidenceSource)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/evidence-sources/{evidenceSource}", http.MethodDelete, mp.deletePMSEvidenceSource)

	// See pms_output_formatter.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/output-formatters", http.MethodPost, mp.postPMSOutputFormatter)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/output-formatters/{outputFormatter}", http.MethodGet, mp.getPMSOutputFormatter)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/output-formatters/{outputFormatter}", http.MethodPatch, mp.patchPMSOutputFormatter)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/output-formatters/{outputFormatter}", http.MethodDelete, mp.deletePMSOutputFormatter)

	// See pms_policy_output_formatter_binding.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/output-formatter-bindings", http.MethodPost, mp.postPMSOutputFormatterBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/output-formatter-bindings/{binding}", http.MethodGet, mp.getPMSOutputFormatterBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/output-formatter-bindings/{binding}", http.MethodPatch, mp.patchPMSOutputFormatterBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/output-formatter-bindings/{binding}", http.MethodDelete, mp.deletePMSOutputFormatterBinding)

	// See pms_policy_evidence_source_binding.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/evidence-source-bindings", http.MethodPost, mp.postPMSEvidenceSourceBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/evidence-source-bindings/{binding}", http.MethodGet, mp.getPMSEvidenceSourceBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/evidence-source-bindings/{binding}", http.MethodPatch, mp.patchPMSEvidenceSourceBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/evidence-source-bindings/{binding}", http.MethodDelete, mp.deletePMSEvidenceSourceBinding)

	// See pms_policy_identity_list_binding.go
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/identity-list-bindings", http.MethodPost, mp.postPMSIdentityListBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/identity-list-bindings/{binding}", http.MethodGet, mp.getPMSIdentityListBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/identity-list-bindings/{binding}", http.MethodPatch, mp.patchPMSIdentityListBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v2/policies/{policy}/identity-list-bindings/{binding}", http.MethodDelete, mp.deletePMSIdentityListBinding)

	// See firefly_contract_listener_test.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/contracts/listeners", http.MethodPost, mp.postFireFlyContractListener)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/contracts/listeners/{id}", http.MethodGet, mp.getFireFlyContractListener)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/contracts/listeners/{id}", http.MethodDelete, mp.deleteFireFlyContractListener)

	// See firefly_subscription_test.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/subscriptions", http.MethodPost, mp.postFireFlySubscription)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/subscriptions/{id}", http.MethodGet, mp.getFireFlySubscription)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/subscriptions/{id}", http.MethodDelete, mp.deleteFireFlySubscription)

	// See group_test.go
	mp.register("/api/v1/groups", http.MethodPost, mp.postGroup)
	mp.register("/api/v1/groups/{group}", http.MethodGet, mp.getGroup)
	mp.register("/api/v1/groups/{group}", http.MethodPatch, mp.patchGroup)
	mp.register("/api/v1/groups/{group}", http.MethodDelete, mp.deleteGroup)

	// See group_membership_test.go
	mp.register("/api/v1/users", http.MethodPost, mp.postUser)
	mp.register("/api/v1/users/{user}", http.MethodGet, mp.getUser)
	mp.register("/api/v1/users/{user}", http.MethodPatch, mp.patchUser)
	mp.register("/api/v1/users/{user}", http.MethodDelete, mp.deleteUser)
	mp.register("/api/v1/groups/{group}/members", http.MethodGet, mp.listGroupMembers)
	mp.register("/api/v1/groups/{group}/members", http.MethodPost, mp.postGroupMember)
	mp.register("/api/v1/groups/{group}/members/{member}", http.MethodDelete, mp.deleteGroupMember)

	// See stacks_test.go
	mp.register("/api/v1/environments/{env}/stacks", http.MethodPost, mp.postStacks)
	mp.register("/api/v1/environments/{env}/stacks/{stack}", http.MethodGet, mp.getStacks)
	mp.register("/api/v1/environments/{env}/stacks/{stack}", http.MethodPut, mp.putStacks)
	mp.register("/api/v1/environments/{env}/stacks/{stack}", http.MethodDelete, mp.deleteStacks)
	// See application_test.go
	mp.register("/api/v1/applications", http.MethodPost, mp.postApplication)
	mp.register("/api/v1/applications/{application}", http.MethodGet, mp.getApplication)
	mp.register("/api/v1/applications/{application}", http.MethodPatch, mp.patchApplication)
	mp.register("/api/v1/applications/{application}", http.MethodDelete, mp.deleteApplication)

	// See apikey_test.go
	mp.register("/api/v1/applications/{application}/api-keys", http.MethodPost, mp.postApiKey)
	mp.register("/api/v1/applications/{application}/api-keys/{api-key}", http.MethodGet, mp.getApiKey)
	mp.register("/api/v1/applications/{application}/api-keys/{api-key}", http.MethodDelete, mp.deleteApiKey)

	// See service_access_test.go
	mp.register("/api/v1/service-access/{service}/permissions", http.MethodPost, mp.postServiceAccessPermission)
	mp.register("/api/v1/service-access/{service}/permissions/{permission}", http.MethodGet, mp.getServiceAccessPermission)
	mp.register("/api/v1/service-access/{service}/permissions/{permission}", http.MethodDelete, mp.deleteServiceAccessPermission)

	// See service_access_policy_test.go
	mp.register("/api/v1/service-access/{service}/policies", http.MethodPost, mp.postServiceAccessPolicy)
	mp.register("/api/v1/service-access/{service}/policies/{policy}", http.MethodGet, mp.getServiceAccessPolicy)
	mp.register("/api/v1/service-access/{service}/policies/{policy}", http.MethodDelete, mp.deleteServiceAccessPolicy)

	// See stack_access_test.go
	mp.register("/api/v1/stack-access/{stack}/permissions", http.MethodPost, mp.postStackAccessPermission)
	mp.register("/api/v1/stack-access/{stack}/permissions/{permission}", http.MethodGet, mp.getStackAccessPermission)
	mp.register("/api/v1/stack-access/{stack}/permissions/{permission}", http.MethodDelete, mp.deleteStackAccessPermission)

	// see wfe_workflow_test.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/workflows/{workflow}", "PUT", mp.putWFEWorkflow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/workflows/{workflow}", "GET", mp.getWFEWorkflow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/workflows/{workflow}", "PATCH", mp.patchWFEWorkflow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/workflows/{workflow}", "DELETE", mp.deleteWFEWorkflow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/workflows/{workflow}/versions", "POST", mp.postWFEWorkflowVersion)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/workflows/{workflow}/versions/{version}", "GET", mp.getWFEWorkflowVersion)

	// See wfe_stream_test.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/streams/{stream}", "PUT", mp.putWFEStream)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/streams/{stream}", "GET", mp.getWFEStream)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/streams/{stream}", "DELETE", mp.deleteWFEStream)

	// See wfe_stream_factory_test.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/stream-factories/{streamFactory}", "PUT", mp.putWFEStreamFactory)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/stream-factories/{streamFactory}", "GET", mp.getWFEStreamFactory)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/stream-factories/{streamFactory}", "DELETE", mp.deleteWFEStreamFactory)

	// See account_access_policy_test.go
	mp.register("/api/v1/account-access/policies", http.MethodPost, mp.postAccountAccessPolicy)
	mp.register("/api/v1/account-access/policies/{policy}", http.MethodGet, mp.getAccountAccessPolicy)
	mp.register("/api/v1/account-access/policies/{policy}", http.MethodDelete, mp.deleteAccountAccessPolicy)

	// See canton_party_test.go
	mp.register("/endpoint/{env}/{service}/node/parties", http.MethodPut, mp.putCantonParty)
	mp.register("/endpoint/{env}/{service}/node/parties/{party}", http.MethodGet, mp.getCantonParty)
	mp.register("/endpoint/{env}/{service}/node/parties/{party}", http.MethodPatch, mp.patchCantonParty)

	// See connector_flow_config_binding_test.go
	// See connector_flow_test.go
	mp.register("/endpoint/{env}/{service}/rest/api/v1/metadata/connector-flows/{flow}/deploy", http.MethodPost, mp.deployConnectorFlow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/metadata/connector-flows/{flow}/upgrade", http.MethodPost, mp.upgradeConnectorFlow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/metadata/connector-flows/{flow}", http.MethodGet, mp.getConnectorFlowTemplate)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/metadata/connector-flows/{flow}/versions/{version}/definition", http.MethodGet, mp.getConnectorFlowTemplate)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/metadata/connector-flows/{flow}/versions", http.MethodGet, mp.listConnectorFlowVersions)
	mp.register("/api/v1/catalog/web3ecosystems/{ecosystem}/defaults", http.MethodGet, mp.getCatalogWeb3EcosystemDefaults)
	mp.register("/api/v1/catalog/web3ecosystems/{ecosystem}/networks", http.MethodGet, mp.getCatalogWeb3EcosystemNetworks)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/connector-flows/{flow}", http.MethodGet, mp.getConnectorFlow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/connector-flows/{flow}", http.MethodDelete, mp.deleteConnectorFlow)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/connector-flows/{flow}", http.MethodPatch, mp.patchConnectorFlow)

	mp.register("/endpoint/{env}/{service}/rest/api/v1/connector-flows/{flow}/config-profile-bindings", http.MethodGet, mp.listConnectorFlowConfigBindings)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/connector-flows/{flow}/config-profile-bindings/{binding}", http.MethodGet, mp.getConnectorFlowConfigBinding)
	mp.register("/endpoint/{env}/{service}/rest/api/v1/connector-flows/{flow}/config-profile-bindings/{binding}", http.MethodPatch, mp.patchConnectorFlowConfigBinding)

	mp.server = httptest.NewServer(mp.router)
	return mp
}

func (mp *mockPlatform) walletKey(req *http.Request) string {
	vars := mux.Vars(req)
	return vars["env"] + "/" + vars["service"] + "/" + vars["wallet"]
}

func (mp *mockPlatform) isWMSWalletKey(key string) bool {
	return mp.wmsWallets[key] != nil
}

func (mp *mockPlatform) isWMSWalletRequestBody(raw []byte) bool {
	var probe struct {
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return false
	}
	return len(probe.Config) > 0 && string(probe.Config) != "null"
}

func (mp *mockPlatform) postWallet(res http.ResponseWriter, req *http.Request) {
	raw, err := io.ReadAll(req.Body)
	assert.NoError(mp.t, err)
	req.Body = io.NopCloser(bytes.NewReader(raw))
	if mp.isWMSWalletRequestBody(raw) {
		mp.postWMSWallet(res, req)
	} else {
		mp.postKMSWallet(res, req)
	}
}

func (mp *mockPlatform) getWallet(res http.ResponseWriter, req *http.Request) {
	if mp.isWMSWalletKey(mp.walletKey(req)) {
		mp.getWMSWallet(res, req)
	} else {
		mp.getKMSWallet(res, req)
	}
}

func (mp *mockPlatform) patchWallet(res http.ResponseWriter, req *http.Request) {
	if mp.isWMSWalletKey(mp.walletKey(req)) {
		mp.patchWMSWallet(res, req)
	} else {
		mp.patchKMSWallet(res, req)
	}
}

func (mp *mockPlatform) deleteWallet(res http.ResponseWriter, req *http.Request) {
	if mp.isWMSWalletKey(mp.walletKey(req)) {
		mp.deleteWMSWallet(res, req)
	} else {
		mp.deleteKMSWallet(res, req)
	}
}

func (mp *mockPlatform) checkClearCalls(expected []string) {
	assert.Equal(mp.t, expected, mp.calls)
	mp.calls = []string{}
}

func (mp *mockPlatform) register(pathMatch, method string, handler http.HandlerFunc) {
	mp.router.HandleFunc(pathMatch, func(res http.ResponseWriter, req *http.Request) {
		mp.lock.Lock()
		defer func() {
			mp.lock.Unlock()
			err := recover()
			assert.Nil(mp.t, err)
			if err != nil {
				resString := fmt.Sprintf("%s", err)
				res.Header().Set("Content-Length", strconv.Itoa(len(resString)))
				res.WriteHeader(500)
				res.Write([]byte(resString))
				mp.t.Logf("%s: %s", resString, string(debug.Stack()))
			}
		}()
		sniffed, err := io.ReadAll(req.Body)
		assert.NoError(mp.t, err)
		req.Body = io.NopCloser(bytes.NewBuffer(sniffed))

		genericCall := fmt.Sprintf("%s %s", method, pathMatch)
		fmt.Printf("%s (%s): %s\n", req.URL, genericCall, sniffed)
		mp.calls = append(mp.calls, genericCall)

		handler(res, req)
	}).Methods(method)
}

func (mp *mockPlatform) respond(res http.ResponseWriter, body interface{}, status int) {
	var bytes []byte
	var err error
	if body != nil {
		bytes, err = json.Marshal(body)
		assert.NoError(mp.t, err)
	}
	res.Header().Set("Content-Length", strconv.Itoa(len(bytes)))
	res.Header().Set("Content-Type", "application/json")
	res.WriteHeader(status)
	if len(bytes) > 0 {
		res.Write(bytes)
	}
}

func (mp *mockPlatform) getBody(req *http.Request, body interface{}) {
	if strings.HasPrefix(req.Header.Get("Content-Type"), "application/x-yaml") {
		err := yaml.NewDecoder(req.Body).Decode(body)
		assert.NoError(mp.t, err)
	} else {
		err := json.NewDecoder(req.Body).Decode(body)
		assert.NoError(mp.t, err)
	}
}

// recordPMSPatchBody decodes a Policy Manager PATCH body into the typed update, and
// records the raw body. Decoding into pointer, slice and map fields gives the server's
// sparse semantics: a field that is absent or null stays nil and leaves the stored value
// alone, while an empty value is non-nil and replaces it.
func (mp *mockPlatform) recordPMSPatchBody(req *http.Request, updates interface{}) []byte {
	rawBody := mp.peekBody(req, updates)
	var wire map[string]interface{}
	assert.NoError(mp.t, json.Unmarshal(rawBody, &wire))
	mp.pmsPatchBodies = append(mp.pmsPatchBodies, wire)
	return rawBody
}

// reserialiseJSON stores a JSON value the way a server does: decoded and encoded again,
// so keys are sorted and whitespace is dropped, but numbers keep every digit.
func (mp *mockPlatform) reserialiseJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value interface{}
	assert.NoError(mp.t, decoder.Decode(&value))
	out, err := json.Marshal(value)
	assert.NoError(mp.t, err)
	return out
}

// pmsPatchHasValue reports whether a raw JSON field of a PATCH body carries a value. As
// on the server, a field that is null is the same as one left out.
func pmsPatchHasValue(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// lastPMSPatchBody is the most recent Policy Manager PATCH body, or nil if there was none.
func (mp *mockPlatform) lastPMSPatchBody() map[string]interface{} {
	if len(mp.pmsPatchBodies) == 0 {
		return nil
	}
	return mp.pmsPatchBodies[len(mp.pmsPatchBodies)-1]
}

func (mp *mockPlatform) peekBody(req *http.Request, body interface{}) []byte {
	rawBody, err := io.ReadAll(req.Body)
	assert.NoError(mp.t, err)
	err = json.Unmarshal(rawBody, &body)
	assert.NoError(mp.t, err)
	return rawBody
}
