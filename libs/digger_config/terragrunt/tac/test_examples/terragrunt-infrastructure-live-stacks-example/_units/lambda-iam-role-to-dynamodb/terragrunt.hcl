terraform {
  source = "git::git@github.com:gruntwork-io/terragrunt-infrastructure-modules-example.git//modules/iam-role?ref=v1.0.0"
}

dependency "db" {
  config_path = "../../db"
}

inputs = {
  role_name = "lambda-dynamodb-role"
}
