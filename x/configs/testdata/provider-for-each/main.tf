# Adapted from internal/configs/testdata/provider_for_each: a provider
# configuration whose for_each is the very expression its resource and its
# module call repeat over, which BuildConfig warns about.
terraform {
  required_providers {
    dummy = {
      source = "my/dummy"
    }
  }
}

locals {
  fe = {}
}

provider "dummy" {
  alias    = "key"
  for_each = local.fe
}

resource "dummy_warning" "test" {
  for_each = local.fe
  provider = dummy.key[each.key]
}

module "mod_warning" {
  source   = "./mod"
  for_each = local.fe
  providers = {
    dummy = dummy.key[each.key]
  }
}
