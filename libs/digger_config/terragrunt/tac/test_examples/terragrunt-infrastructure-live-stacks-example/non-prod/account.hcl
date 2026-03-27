# Set account-wide variables. These are automatically pulled in to configure the remote state bucket in the root
# root.hcl configuration.
locals {
  account_name   = "non-prod"
  aws_account_id = get_env("EX_NON_PROD_ACCOUNT_ID", "111111111111")
}
