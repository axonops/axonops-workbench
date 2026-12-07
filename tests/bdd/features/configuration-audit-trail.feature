# Cross-service behaviour: the configuration service reports what it does to
# the session log. Isolation: per-scenario temporary folder, removed by the
# After hook. Safe to run in parallel.
Feature: Configuration activity in the session log
  As a workbench user
  I want configuration problems to show up in my session log
  So that I can find out why a setting did not load

  Background:
    Given an empty workbench folder
    And the configuration service reports to the session log
    And I start session "s1"

  Scenario: Reading the configuration is recorded as a process entry
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When I load the configuration
    Then the operation succeeds
    And the session log has a PROCESS entry
    And the session log has no ERROR entry

  Scenario: A failure to read the configuration is recorded as an error entry
    Given no config file exists
    When I load the configuration
    Then the operation fails with a missing file error
    And the session log has an ERROR entry

  Scenario: A malformed configuration is recorded as an error entry
    Given a config file that is malformed by having a line with no separator
    When I load the configuration
    Then the operation fails with a parse error
    And the session log has an ERROR entry

  Scenario: Log entries about a malformed configuration never contain the file content
    Given a config file containing:
      """
      [ui]
      hunter2-secret-token
      """
    When I load the configuration
    Then the operation fails with a parse error
    And the session log has an ERROR entry
    And the session log does not contain "hunter2-secret-token"
