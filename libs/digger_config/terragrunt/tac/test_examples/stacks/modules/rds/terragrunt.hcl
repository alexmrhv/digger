terraform {
  source = "git::git@github.com:example/terraform-modules.git//rds?ref=v1.0.0"
}

dependency "vpc" {
  config_path = "../vpc"
}

inputs = {
  engine = "postgres"
}
