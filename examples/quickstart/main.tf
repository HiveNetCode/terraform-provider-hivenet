# Registers your SSH key and creates an Ubuntu VM on the cheapest preset in a
# region. Set HIVENET_TOKEN to an API key first.
terraform {
  # For the lifecycle precondition.
  required_version = ">= 1.2"

  required_providers {
    hivenet = {
      source  = "hivenetcode/hivenet"
      version = "~> 0.1"
    }
  }
}

provider "hivenet" {}

variable "region" {
  description = "A region name from the hivenet_regions data source."
  type        = string
  default     = "FR"
}

variable "ssh_public_key_file" {
  type    = string
  default = "~/.ssh/id_ed25519.pub"
}

# If this key is already on your account, the apply fails with its ID: import
# it, or delete this resource and the depends_on below.
resource "hivenet_ssh_key" "me" {
  name    = "quickstart"
  content = file(pathexpand(var.ssh_public_key_file))
}

data "hivenet_presets" "region" {
  region = var.region
}

# The cheapest paid preset, using the discounted price when there is one.
# $0 presets are internal ones that some accounts can see.
locals {
  prices = {
    for p in data.hivenet_presets.region.presets :
    p.id => coalesce(p.price_discounted, p.hourly_price)
    if coalesce(p.price_discounted, p.hourly_price, 0) > 0
  }
  cheapest_id = length(local.prices) > 0 ? [for id, price in local.prices : id if price == min(values(local.prices)...)][0] : null
}

resource "hivenet_instance" "quickstart" {
  name       = "quickstart"
  preset_id  = local.cheapest_id
  image_type = "vm"
  image_id   = "ubuntu24.04"

  # A new instance gets the key registered most recently.
  depends_on = [hivenet_ssh_key.me]

  lifecycle {
    precondition {
      condition     = local.cheapest_id != null
      error_message = "No presets with a price in region ${var.region}. Pick a region from the hivenet_regions data source."
    }
  }
}

output "instance" {
  value = {
    id          = hivenet_instance.quickstart.id
    status      = hivenet_instance.quickstart.status
    location    = hivenet_instance.quickstart.location
    hourly_rate = hivenet_instance.quickstart.hourly_rate
  }
}
