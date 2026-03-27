terraform {
  source = "git::git@github.com:example/terraform-modules.git//vpc?ref=v1.0.0"
}

inputs = {
  cidr_block = "10.0.0.0/16"
}
