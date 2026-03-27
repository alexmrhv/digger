locals {
  env = "dev"
}

unit "vpc" {
  source = "./modules/vpc"
  path   = "vpc"
}

unit "rds" {
  source = "./modules/rds"
  path   = "rds"
}
