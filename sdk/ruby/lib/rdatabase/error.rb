# frozen_string_literal: true

module RDatabase
  # Non-2xx API response (status > 0) or transport failure (status == 0).
  class Error < StandardError
    attr_reader :status, :code, :field, :request_id

    def initialize(status, code, message, field: nil, request_id: nil)
      super(message)
      @status = status
      @code = code
      @field = field
      @request_id = request_id
    end
  end
end
