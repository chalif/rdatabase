# frozen_string_literal: true

require "json"
require "net/http"
require "time"
require "uri"

require_relative "rdatabase/error"
require_relative "rdatabase/client"

module RDatabase
  VERSION = "0.1.0"
end
