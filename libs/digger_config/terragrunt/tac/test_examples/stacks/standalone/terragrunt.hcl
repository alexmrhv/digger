terraform {
  source = "git::git@github.com:example/terraform-modules.git//lambda?ref=v1.0.0"
}

inputs = {
  function_name = "my-function"
}
