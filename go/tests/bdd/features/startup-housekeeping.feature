# What the workbench does to the config folder when it starts. Creating the
# folder with mode 0700 and reporting an unwritable parent live in the
# start-up command and are covered by its unit tests (cmd/workbench is a main
# package and cannot be driven from here). The clean-up of interrupted saves
# is covered here, next to the cases in config-security.feature.
#
# Isolation: each scenario uses its own temporary folder.
Feature: Start-up clean-up of the config folder
  As a workbench user
  I want leftovers of an interrupted save removed when the workbench starts
  So that the config folder does not fill up, and nothing else is touched

  Background:
    Given an empty workbench folder

  Scenario Outline: Files that are not leftovers of a save are kept
    Given a config file containing:
      """
      [ui]
      language=en
      """
    And an old file named "<name>" is in the config folder
    When the workbench starts up
    Then the operation succeeds
    And "<name>" is still in the config folder
    And the value of "language" in section "ui" is "en"

    Examples:
      | name                  |
      | app-config.cfg.bak    |
      | app-config.cfg.tmp    |
      | notes.tmp             |
      | other.cfg.123.tmp     |
      | app-config.cfg~       |

  Scenario: A folder named like a leftover is kept
    Given a config file containing:
      """
      [ui]
      language=en
      """
    And an old folder named "app-config.cfg.123.tmp" is in the config folder
    When the workbench starts up
    Then the operation succeeds
    And "app-config.cfg.123.tmp" is still in the config folder

  Scenario: Start-up without a config folder is not an error
    When the workbench starts up
    Then the operation succeeds
    And the config file still does not exist

  Scenario: Start-up without a config file keeps a recent leftover and removes a stale one
    Given no config file exists
    And a stale temporary config file was left by an interrupted save
    And a recent temporary config file was left by an interrupted save
    When the workbench starts up
    Then the operation succeeds
    And the stale temporary config file is gone
    And the recent temporary config file still exists
