# Behaviour of the workbench configuration file (app-config.cfg).
#
# Isolation: every scenario works in its own temporary folder, which the
# After hook removes even when the scenario fails. Scenarios share no state
# and are safe to run in parallel.
#
# Known quirks kept on purpose for compatibility with the previous
# (Electron) release: comments are dropped whenever the file is written,
# a line holding only whitespace is a parse error, and %(key)s placeholders
# only resolve against keys of the same section.
Feature: Workbench configuration file
  As a workbench user
  I want my settings to be read and saved reliably
  So that a bad edit or a missing file never silently corrupts my configuration

  Background:
    Given an empty workbench folder

  Scenario: Values are read from the configuration file
    Given a config file containing:
      """
      [ui]
      theme=dark
      zoom: 110

      [logging]
      enabled=true
      """
    Then the value of "theme" in section "ui" is "dark"
    And the value of "zoom" in section "ui" is "110"
    And the value of "enabled" in section "logging" is "true"

  Scenario: A section or key that does not exist is reported as not found
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When I read "colour" in section "ui"
    Then no value is found
    And the operation succeeds
    When I read "theme" in section "sidebar"
    Then no value is found
    And the operation succeeds

  Scenario: Windows line endings are accepted
    Given a config file with Windows line endings containing:
      """
      [ui]
      theme=dark
      zoom=110
      """
    Then the value of "theme" in section "ui" is "dark"
    And the value of "zoom" in section "ui" is "110"

  Scenario: Every section is listed with its stored, unexpanded values
    Given a config file containing:
      """
      [paths]
      base=/data
      logs=%(base)s/logs

      [ui]
      theme=dark
      """
    When I read the whole configuration
    Then section "paths" holds "logs" as "%(base)s/logs"
    And section "ui" holds "theme" as "dark"

  Scenario: A changed value is saved and read back
    Given a config file containing:
      """
      [ui]
      language=en

      [updates]
      checkForUpdates=true
      """
    When I set "language" in section "ui" to "fr"
    Then the operation succeeds
    And the value of "language" in section "ui" is "fr"
    And the value of "checkForUpdates" in section "updates" is "true"

  Scenario: A setting that is new to an existing section is added
    Given a config file containing:
      """
      [features]
      localClusters=true
      """
    When I set "axonOpsIntegration" in section "features" to "false"
    Then the operation succeeds
    And the value of "axonOpsIntegration" in section "features" is "false"
    And the value of "localClusters" in section "features" is "true"

  Scenario: A text setting may be set to the empty string
    Given a config file containing:
      """
      [features]
      cqlSnippetsAuthorName=Test User
      """
    When I set "cqlSnippetsAuthorName" in section "features" to ""
    Then the operation succeeds
    And the value of "cqlSnippetsAuthorName" in section "features" is ""

  Scenario: Saving a loaded configuration keeps its values but drops comments
    Given a config file containing:
      """
      ; user notes
      [ui]
      # keep it dark
      theme=dark
      """
    When I load the configuration and save it again
    Then the operation succeeds
    And the value of "theme" in section "ui" is "dark"
    And the config file contains no comments

  Scenario: Setting a key in a section that does not exist is rejected
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When I set "autoUpdate" in section "updates" to "true"
    Then the operation fails with a missing section error
    And the config file is unchanged

  Scenario Outline: A value containing a line break is rejected
    Given a config file containing:
      """
      [features]
      cqlSnippetsAuthorName=Test User
      """
    When I set "cqlSnippetsAuthorName" in section "features" to a value containing a <break>
    Then the operation fails with an invalid value error
    And the config file is unchanged

    Examples:
      | break           |
      | line feed       |
      | carriage return |
      | next line       |
      | line separator  |
      | paragraph break |

  Scenario Outline: A key that could not be read back is never accepted
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When I set the key <key> in section "ui" to "x"
    Then the operation fails with a rejected setting error
    And the config file is unchanged

    Examples:
      | key                  |
      | "bad=key"            |
      | "bad:key"            |
      | " padded"            |
      | ";commented"         |
      | "#commented"         |
      | "[bracketed"         |
      | ""                   |

  Scenario: Saving nothing is rejected
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When I save an empty document
    Then the operation fails with an invalid value error
    And the config file is unchanged

  Scenario: A configuration file that is missing cannot be loaded
    Given no config file exists
    When I load the configuration
    Then the operation fails with a missing file error

  Scenario: Changing a value does not create a configuration file that is missing
    Given no config file exists
    When I set "language" in section "ui" to "fr"
    Then the operation fails with an unavailable file error
    And the error message does not mention the workbench folder
    And the config file still does not exist

  Scenario Outline: A malformed configuration file is rejected
    Given a config file that is malformed by having <defect>
    When I load the configuration
    Then the operation fails with a parse error

    Examples:
      | defect                       |
      | a key before any section     |
      | a line with no separator     |
      | a whitespace-only line       |

  Scenario: A malformed file is left untouched when a change is attempted
    Given a config file that is malformed by having a key before any section
    When I set "language" in section "ui" to "fr"
    Then the operation fails with a parse error
    And the config file is unchanged

  Scenario: A cancelled request is not served
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When I load the configuration after the request was cancelled
    Then the operation fails with a cancelled error

  Scenario: Several settings are saved together in one write
    Given a config file containing:
      """
      [security]
      loggingEnabled=false

      [limit]
      sessions=10
      sandbox=1

      [ui]
      language=en
      """
    And the configuration service reports to the session log
    When I set these settings together:
      | section  | key            | value |
      | security | loggingEnabled | true  |
      | limit    | sessions       | 25    |
      | limit    | sandbox        | 3     |
      | ui       | language       | fr    |
    Then the operation succeeds
    And the value of "loggingEnabled" in section "security" is "true"
    And the value of "sessions" in section "limit" is "25"
    And the value of "sandbox" in section "limit" is "3"
    And the value of "language" in section "ui" is "fr"

  Scenario: An empty list of settings changes nothing
    Given a config file containing:
      """
      [ui]
      language=en
      """
    When I set these settings together:
      | section | key | value |
    Then the operation succeeds
    And the config file is unchanged

  Scenario: When a setting is repeated the last value wins
    Given a config file containing:
      """
      [limit]
      sessions=10
      """
    When I set these settings together:
      | section | key      | value |
      | limit   | sessions | 5     |
      | limit   | sessions | 7     |
    Then the operation succeeds
    And the value of "sessions" in section "limit" is "7"

  Scenario: A cancelled request does not save settings
    Given a config file containing:
      """
      [limit]
      sessions=10
      """
    When I set these settings together after the request was cancelled:
      | section | key      | value |
      | limit   | sessions | 5     |
    Then the operation fails with a cancelled error
    And the config file is unchanged

  Scenario: Settings for a section missing from the file are not partly saved
    Given a config file containing:
      """
      [ui]
      language=en
      """
    When I set these settings together:
      | section | key      | value |
      | ui      | language | fr    |
      | limit   | sessions | 5     |
    Then the operation fails with a missing section error
    And the config file is unchanged

