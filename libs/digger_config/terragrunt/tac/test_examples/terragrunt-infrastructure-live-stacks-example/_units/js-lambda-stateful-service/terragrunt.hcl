terraform {
  source = "git::git@github.com:gruntwork-io/terragrunt-infrastructure-modules-example.git//modules/lambda?ref=v1.0.0"
}

dependency "role" {
  config_path = "../roles/lambda-iam-role-to-dynamodb"
}

dependency "db" {
  config_path = "../db"
}

inputs = {
  function_name = "lambda-service"
  runtime       = "nodejs22.x"
  handler       = "index.handler"
  memory        = 128
  timeout       = 3
}
