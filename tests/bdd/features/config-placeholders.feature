# Placeholder expansion: a value may refer to another key of the same section
# with %(key)s. Read-only feature, nothing is persisted outside the per-scenario
# temporary folder (removed by the After hook). Safe to run in parallel.
Feature: Configuration placeholders
  As a workbench user
  I want values to be built from other values in the same section
  So that a path or name only has to be written once

  Background:
    Given an empty workbench folder

  Scenario: A placeholder is replaced by the value of another key in its section
    Given a config file containing:
      """
      [paths]
      base=/data
      logs=%(base)s/logs
      """
    Then the value of "logs" in section "paths" is "/data/logs"

  Scenario: Placeholders can refer to keys that themselves contain placeholders
    Given a config file containing:
      """
      [paths]
      root=/data
      base=%(root)s/workbench
      logs=%(base)s/logs
      """
    Then the value of "logs" in section "paths" is "/data/workbench/logs"

  Scenario: One value may use the same placeholder several times
    Given a config file containing:
      """
      [paths]
      name=axon
      pair=%(name)s-%(name)s
      """
    Then the value of "pair" in section "paths" is "axon-axon"

  Scenario: A placeholder naming a key that does not exist fails to expand
    Given a config file containing:
      """
      [paths]
      logs=%(base)s/logs
      """
    When I read "logs" in section "paths"
    Then the key is reported as present
    And the operation fails with an interpolation error

  Scenario: A placeholder cannot see keys of another section
    Given a config file containing:
      """
      [paths]
      base=/data

      [ui]
      logs=%(base)s/logs
      """
    When I read "logs" in section "ui"
    Then the operation fails with an interpolation error

  Scenario: Placeholders that refer to each other fail instead of looping forever
    Given a config file containing:
      """
      [paths]
      a=%(b)s
      b=%(a)s
      """
    When I read "a" in section "paths"
    Then the operation fails with an interpolation error

  Scenario: Text that only resembles a placeholder is left alone
    Given a config file containing:
      """
      [paths]
      odd=100%
      other=%(not closed
      """
    Then the value of "odd" in section "paths" is "100%"
    And the value of "other" in section "paths" is "%(not closed"
