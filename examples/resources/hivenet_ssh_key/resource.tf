resource "hivenet_ssh_key" "laptop" {
  name    = "laptop"
  content = file("~/.ssh/id_ed25519.pub")
}

data "hivenet_presets" "fr" {
  region = "FR"
}

resource "hivenet_instance" "web" {
  name       = "web-1"
  preset_id  = data.hivenet_presets.fr.presets[0].id
  image_type = "vm"
  image_id   = "ubuntu24.04"

  # A new instance gets the key registered most recently.
  depends_on = [hivenet_ssh_key.laptop]
}
