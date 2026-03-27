terraform {
  source = "git::git@github.com:gruntwork-io/terragrunt-infrastructure-modules-example.git//modules/dynamodb?ref=v1.0.0"
}

inputs = {
  table_name    = "app-table"
  hash_key      = "Id"
  hash_key_type = "S"
}
