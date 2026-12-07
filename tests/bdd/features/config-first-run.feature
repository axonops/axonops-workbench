# A first start finds no configuration file. The workbench writes one from its
# defaults so that the settings can be read and the licence acknowledgement can
# be kept. A file that is already there is never replaced.
#
# Isolation: each scenario uses its own temporary folder, removed by the After
# hook. Safe to run in parallel.
Feature: First-run configuration
  As a new workbench user
  I want the application to create its configuration on first start
  So that my settings and my acknowledgement of the licence notice are kept

  Background:
    Given an empty workbench folder
    And the config folder exists

  Scenario: A first start creates the configuration from the defaults
    Given no config file exists
    When the workbench seeds its configuration from these defaults:
      """
      [security]
      loggingEnabled=false
      cassandraCopyrightAcknowledged=false

      [ui]
      language=en
      """
    Then the operation succeeds
    And the config file was created
    And the config file mode is 0600
    And the value of "language" in section "ui" is "en"
    And the value of "loggingEnabled" in section "security" is "false"

  Scenario: The licence acknowledgement survives the next start
    Given no config file exists
    And the workbench seeds its configuration from these defaults:
      """
      [security]
      cassandraCopyrightAcknowledged=false
      """
    When I set "cassandraCopyrightAcknowledged" in section "security" to "true"
    And the workbench seeds its configuration from these defaults:
      """
      [security]
      cassandraCopyrightAcknowledged=false
      """
    Then the config file was not created
    And the value of "cassandraCopyrightAcknowledged" in section "security" is "true"

  Scenario: An existing configuration is never replaced
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When the workbench seeds its configuration from these defaults:
      """
      [ui]
      theme=light
      """
    Then the operation succeeds
    And the config file was not created
    And the config file is unchanged

  Scenario: An existing but unreadable configuration is not replaced either
    Given a config file that is malformed by having a line with no separator
    When the workbench seeds its configuration from these defaults:
      """
      [ui]
      theme=light
      """
    Then the config file was not created
    And the config file is unchanged

  Scenario: Defaults that cannot be read write nothing
    Given no config file exists
    When the workbench seeds its configuration from these defaults:
      """
      theme=before any section
      """
    Then the operation fails
    And the config file still does not exist
