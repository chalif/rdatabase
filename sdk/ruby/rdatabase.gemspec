# frozen_string_literal: true

require_relative "lib/rdatabase"

Gem::Specification.new do |spec|
  spec.name = "rdatabase"
  spec.version = RDatabase::VERSION
  spec.authors = ["rdatabase"]
  spec.summary = "Official Ruby client for the rdatabase analytics API"
  spec.description = "A dependency-free Ruby client for rdatabase: Redis-buffered event writes with ClickHouse analytics, CRUD and queries."
  spec.homepage = "https://github.com/rdatabase/rdatabase"
  spec.license = "MIT"
  spec.required_ruby_version = ">= 2.6"

  spec.files = Dir["lib/**/*.rb", "README.md", "LICENSE"]
  spec.require_paths = ["lib"]
  spec.metadata["source_code_uri"] = spec.homepage
end
