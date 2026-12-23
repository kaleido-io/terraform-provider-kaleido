resource "kaleido_platform_group" "treasury" {
  name = "treasury"
}

# The treasury group signs with the treasury keys in the payments keystore.
resource "kaleido_platform_grant" "treasury_signers" {
  name              = "treasury-signers-payments"
  description       = "Treasury signs payments with the treasury keys"
  group_id          = kaleido_platform_group.treasury.id
  permission_set_id = kaleido_platform_permission_set.key_signers.id
  params_json       = jsonencode({ keystore = "payments" })
}

# ...and can reach the Key Manager's endpoint, with the built-in service-api-user set.
data "kaleido_platform_permission_set" "service_api_user" {
  name = "service-api-user"
}

resource "kaleido_platform_grant" "treasury_km_host" {
  name              = "treasury-km1-host"
  group_id          = kaleido_platform_group.treasury.id
  permission_set_id = data.kaleido_platform_permission_set.service_api_user.id
  params_json       = jsonencode({ service = kaleido_platform_service.km1.id })
}

# A grant with an inline set of its own: read every key in the Key Manager.
resource "kaleido_platform_grant" "auditor_keys" {
  name           = "auditor-km1-keys"
  application_id = kaleido_platform_application.auditor.id
  permission_set_json = jsonencode({
    permissions = [{
      type    = "keymanager.key"
      actions = ["read"]
      conditions = [
        { field = "resource.within.service.id", op = "eq", values = [kaleido_platform_service.km1.id] },
      ]
    }]
  })
}

# A service's own calls, with no user: the EVM connector calls the chain through the EVM gateway.
# With no group_id or application_id, workload names the service the grant is for.
data "kaleido_platform_permission_set" "evmgateway_caller" {
  name = "evmgateway-caller"
}

resource "kaleido_platform_grant" "connector_gateway" {
  name              = "evmconn1-evmgw1"
  workload          = kaleido_platform_service.evmconn1.id
  permission_set_id = data.kaleido_platform_permission_set.evmgateway_caller.id
  params_json       = jsonencode({ service = kaleido_platform_service.evmgw1.id })
}
