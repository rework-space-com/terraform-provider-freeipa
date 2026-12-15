resource "freeipa_host" "vip" {
  name = "fr-preprod-lbb.example.test"
}

resource "freeipa_host" "node" {
  name = "fr-preprod-lbb03.example.test"
}

resource "freeipa_host_managedby_membership" "vip_managers" {
  host = freeipa_host.vip.name
  hosts = [
    freeipa_host.node.name,
    "fr-preprod-lbb04.example.test",
  ]
  identifier = "vip-managers"
}
