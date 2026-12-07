# The AI section of the Settings dialog chooses the provider that turns
# questions in plain language into CQL, and keeps each provider's model, base
# URL and API key. Provider, models and URLs are written to the app config; an
# API key goes to the OS keychain and is never answered back to the page,
# which only learns whether one is stored.
#
# Isolation: each scenario works in its own temporary workbench folder with an
# in-memory keychain. Both are dropped in the After hook. Scenarios are
# parallel-safe.
Feature: AI settings in the Settings dialog
  As a workbench user
  I want to choose the AI provider and model and store its API key
  So that I can ask questions about my data in plain language

  Background:
    Given an empty workbench folder
    And the ipc layer over the AI settings service

  Scenario: With nothing saved, every provider is listed with its defaults and no provider is chosen
    When the main window invokes "settings:ai:get"
    Then the call succeeds
    And no AI provider is chosen
    And the AI providers listed are "anthropic,openai,gemini,ollama,openrouter"
    And the AI provider "anthropic" has no key stored

  Scenario: The chosen provider, model and URL are saved to the config
    When the main window invokes "settings:ai:save" with the payload {"provider":"ollama","providers":[{"id":"ollama","model":"llama3:8b","url":"http://gpu-box:11434/v1"}]}
    Then the call succeeds
    And the chosen AI provider is "ollama"
    And the AI provider "ollama" has the model "llama3:8b" and the URL "http://gpu-box:11434/v1"
    And the config value "ai.provider" is "ollama"
    And the config value "ai.ollamaModel" is "llama3:8b"

  Scenario: An API key is kept in the keychain and only its presence is answered
    When the main window invokes "settings:ai:key:set" with the payload {"provider":"anthropic","key":"sk-ant-test-0001"}
    Then the call succeeds
    And the keychain holds the AI key "sk-ant-test-0001" for "anthropic"
    And the config file does not contain "sk-ant-test-0001"
    When the main window invokes "settings:ai:get"
    Then the call succeeds
    And the AI provider "anthropic" has a key stored
    And the answer does not contain "sk-ant-test-0001"

  Scenario: A stored key is removed
    Given the AI key "sk-openai-0002" is stored for "openai"
    When the main window invokes "settings:ai:key:delete" with the payload {"provider":"openai"}
    Then the call succeeds
    And the keychain holds no AI key for "openai"

  Scenario Outline: A refused value is answered as an invalid payload and nothing is saved
    When the main window invokes "<channel>" with the payload <payload>
    Then the call is refused as an invalid payload
    And the refusal does not contain "<secret>"
    And the config value "ai.provider" is ""
    And the keychain holds no AI key for "openai"

    Examples:
      | channel             | payload                                                                     | secret      |
      | settings:ai:save    | {"provider":"skynet"}                                                       | skynet      |
      | settings:ai:save    | {"provider":"openai","providers":[{"id":"openai","model":"gpt 4"}]}         | gpt 4       |
      | settings:ai:save    | {"provider":"openai","providers":[{"id":"openai","url":"file:///etc/passwd"}]} | /etc/passwd |
      | settings:ai:save    | {"provider":"openai","providers":[{"id":"openai","url":"https://me:pw@h/v1"}]} | me:pw       |
      | settings:ai:key:set | {"provider":"openai","key":"sk with space"}                                 | sk with     |
      | settings:ai:key:set | {"provider":"ollama","key":"sk-0003"}                                       | sk-0003     |
      | settings:ai:key:set | {"provider":"skynet","key":"sk-0004"}                                       | sk-0004     |

  Scenario: Only the main window may use the AI settings channels
    When the webview-1 window invokes "settings:ai:get"
    Then the call is refused for this window

  Scenario: Testing a provider that answers says AI queries are ready
    Given the AI provider "openai" is chosen
    When the main window invokes "settings:ai:key:set" with the payload {"provider":"openai","key":"sk-test-0002"}
    And the main window invokes "settings:ai:test"
    Then the call succeeds
    And the check reports the reason "ok" and the message ""
    And the provider was asked with the key "sk-test-0002"
    And the answer does not mention "sk-test-0002"

  Scenario: Testing a refused key gives the provider's own reason
    Given the AI provider "gemini" is chosen
    And the provider refuses with the reason "auth", the status 400 and the message "API key not valid. Please pass a valid API key."
    When the main window invokes "settings:ai:key:set" with the payload {"provider":"gemini","key":"sk-test-0003"}
    And the main window invokes "settings:ai:test"
    Then the call succeeds
    And the check reports the reason "auth" and the message "API key not valid. Please pass a valid API key."
    And the answer does not mention "sk-test-0003"

  Scenario: Testing a provider with no key stored says what is missing and asks nothing
    Given the AI provider "openai" is chosen
    When the main window invokes "settings:ai:test"
    Then the call succeeds
    And the check reports the reason "not-configured" and the message ""
    And the provider was not asked

  Scenario: Testing a provider that cannot be reached says so
    Given the AI provider "ollama" is chosen
    And the provider refuses with the reason "network", the status 0 and the message "connection refused"
    When the main window invokes "settings:ai:test"
    Then the call succeeds
    And the check reports the reason "network" and the message "connection refused"

  Scenario: The model field lists the provider's models, asked with the stored key
    Given the AI provider "gemini" is chosen
    And the provider offers the models "gemini-2.5-pro,gemini-2.5-flash"
    When the main window invokes "settings:ai:key:set" with the payload {"provider":"gemini","key":"sk-test-0004"}
    And the main window invokes "settings:ai:models" with the payload {"provider":"gemini"}
    Then the call succeeds
    And the models listed are "gemini-2.5-flash,gemini-2.5-pro"
    And the provider was asked with the key "sk-test-0004"
    And the answer does not mention "sk-test-0004"

  Scenario: Models that cannot be listed leave the model to be typed, with the reason
    Given the AI provider "openai" is chosen
    And the provider refuses with the reason "auth", the status 401 and the message "Incorrect API key provided"
    When the main window invokes "settings:ai:key:set" with the payload {"provider":"openai","key":"sk-test-0005"}
    And the main window invokes "settings:ai:models" with the payload {"provider":"openai"}
    Then the call succeeds
    And no models are listed, for the reason "auth"

  Scenario: Models are not asked for without a stored key
    Given the AI provider "openai" is chosen
    And the provider offers the models "gpt-4o"
    When the main window invokes "settings:ai:models" with the payload {"provider":"openai"}
    Then the call succeeds
    And no models are listed, for the reason "not-configured"
    And the provider was not asked
