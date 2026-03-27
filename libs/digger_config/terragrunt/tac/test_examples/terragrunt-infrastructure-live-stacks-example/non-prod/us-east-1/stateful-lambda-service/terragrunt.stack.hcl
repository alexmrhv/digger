locals {
  name = "${get_env("EX_APP_PREFIX", "")}stateful-lambda-service-dev"
}

unit "lambda_service" {
  source = "../../../_units/js-lambda-stateful-service"

  path = "service"
}

unit "db" {
  source = "../../../_units/dynamodb-table"

  path = "db"
}

unit "role" {
  source = "../../../_units/lambda-iam-role-to-dynamodb"

  path = "roles/lambda-iam-role-to-dynamodb"
}
