# Read, resolve and sign with the keys in one keystore of a Key Manager, and read that keystore.
# The keystore is a param: each grant of the set names its own.
resource "kaleido_platform_permission_set" "key_signers" {
  name        = "treasury-key-signers"
  description = "Read, resolve and sign with the keys in a keystore"
  permissions_json = jsonencode([
    {
      type    = "keymanager.key"
      actions = ["read", "resolve", "sign"]
      conditions = [
        { field = "resource.within.keystore.name", op = "eq", param = "keystore" },
      ]
    },
    {
      type    = "keymanager.keystore"
      actions = ["read"]
      conditions = [
        { field = "resource.name", op = "eq", param = "keystore" },
      ]
    },
  ])
  params_json = jsonencode([{ name = "keystore", description = "The keystore", type = "string" }])
}
