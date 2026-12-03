# What the webview may and may not do to the configuration. Every
# renderer-facing call is untrusted input, so these scenarios cover invalid
# values as well as the happy path.
#
# Isolation: each scenario uses its own temporary folder, removed by the After
# hook. Safe to run in parallel.
Feature: Configuration safety against a compromised renderer
  As a workbench user
  I want the web view to change only the settings it is meant to change
  So that a bug or an injected script cannot rewrite files or run programs

  Background:
    Given an empty workbench folder

  Scenario: The web view can read values, read everything and set settings, and nothing else
    Then the renderer is limited to reading a value, reading everything and setting one or several values

  Scenario Outline: Settings the settings dialog manages accept valid values
    Given a config file containing:
      """
      [security]
      loggingEnabled=false

      [features]
      containersManagementTool=docker

      [limit]
      sessions=10

      [ui]
      language=en
      """
    When I set "<key>" in section "<section>" to "<value>"
    Then the operation succeeds
    And the value of "<key>" in section "<section>" is "<value>"

    Examples:
      | section  | key                      | value  |
      | security | loggingEnabled           | true   |
      | features | containersManagementTool | podman |
      | features | containersManagementTool | none   |
      | limit    | sessions                 | 25     |
      | ui       | language                 | zh-Hans |

  Scenario Outline: Settings reject values of the wrong kind
    Given a config file containing:
      """
      [security]
      loggingEnabled=false

      [features]
      containersManagementTool=docker

      [limit]
      sessions=10
      sandbox=1

      [ui]
      language=en
      """
    When I set "<key>" in section "<section>" to "<value>"
    Then the operation fails with an invalid value error
    And the config file is unchanged

    Examples:
      | section  | key                      | value        |
      | security | loggingEnabled           | yes          |
      | security | loggingEnabled           |              |
      | features | containersManagementTool | /bin/sh      |
      | limit    | sessions                 | 0            |
      | limit    | sessions                 | 5000         |
      | limit    | sandbox                  | many         |
      | limit    | sandbox                  | 007          |
      | ui       | language                 | ../../escape |

  Scenario Outline: Settings that the settings dialog never writes cannot be changed
    Given a config file containing:
      """
      [ui]
      theme=light

      [limit]
      insertBlobSize=1MB

      [sshtunnel]
      readyTimeout=60000

      [updates]
      checkForUpdates=true

      [containersManagementToolsPaths]
      docker=
      """
    When I set "<key>" in section "<section>" to "<value>"
    Then the operation fails with a rejected setting error
    And the config file is unchanged

    Examples:
      | section                        | key            | value              |
      | ui                             | theme          | dark               |
      | limit                          | insertBlobSize | 1GB                |
      | sshtunnel                      | readyTimeout   | 1                  |
      | updates                        | feedURL        | http://evil.test   |
      | containersManagementToolsPaths | evil           | /tmp               |
      | sidebar                        | anything       | x                  |

  Scenario: A text setting longer than the limit is rejected
    Given a config file containing:
      """
      [features]
      cqlSnippetsAuthorName=Test User
      """
    When I set "cqlSnippetsAuthorName" in section "features" to a text of 129 characters
    Then the operation fails with an invalid value error
    And the config file is unchanged

  Scenario: A placeholder cannot be planted through a setting
    Given a config file containing:
      """
      [features]
      cqlSnippetsAuthorName=Test User
      """
    When I set "cqlSnippetsAuthorName" in section "features" to "%(cqlSnippetsAuthorName)s%(cqlSnippetsAuthorName)s"
    Then the operation fails with an invalid value error
    And the config file is unchanged

  Scenario Outline: Extra paths for a container tool must be existing absolute folders
    Given a config file containing:
      """
      [containersManagementToolsPaths]
      docker=
      podman=
      """
    When I set the extra paths of "<tool>" to <paths>
    Then the operation <outcome>

    Examples:
      | tool   | paths                              | outcome                                    |
      | docker | a folder that exists               | succeeds                                   |
      | podman | two folders that exist             | succeeds                                   |
      | docker | a folder that does not exist       | fails with an invalid value error          |
      | docker | a relative folder                  | fails with an invalid value error          |
      | docker | a folder name containing a quote   | fails with an invalid value error          |
      | docker | a folder name using a variable     | fails with an invalid value error          |
      | docker | a long list of folders             | fails with an invalid value error          |

  Scenario: Placeholders that multiply themselves are refused instead of exhausting memory
    Given a config file where each of 40 keys repeats the previous one twice
    When I read "k40" in section "a"
    Then the operation fails with an interpolation error

  Scenario: Placeholders that multiply beyond the substitution limit are refused
    Given a config file where each of 16 keys repeats the previous one twice
    When I read "k16" in section "a"
    Then the operation fails with an interpolation error

  Scenario: A value that expands beyond the size limit is refused
    Given a config file where "ref" points at a key holding 70000 characters
    When I read "ref" in section "a"
    Then the operation fails with an interpolation error

  Scenario: A reasonable use of placeholders still works
    Given a config file where each of 6 keys repeats the previous one twice
    When I read "k6" in section "a"
    Then the operation succeeds

  Scenario: Parse errors say where the problem is but not what the line said
    Given a config file containing:
      """
      [ui]
      hunter2-secret-token
      """
    When I read "language" in section "ui"
    Then the operation fails with a parse error
    And the error message does not contain "hunter2-secret-token"
    And the error message does not mention the workbench folder

  Scenario: Errors for the web view never show where the file is
    Given no config file exists
    When I read "language" in section "ui"
    Then the operation fails with an unavailable file error
    And the error message does not mention the workbench folder

  Scenario: The whole configuration does not reveal the file location
    Given a config file containing:
      """
      [ui]
      language=en
      """
    Then the renderer reads the whole configuration without learning where the file is

  Scenario: A configuration file with a different mode keeps it
    Given a config file with mode 0640 containing:
      """
      [ui]
      language=en
      """
    When I set "language" in section "ui" to "fr"
    Then the operation succeeds
    And the config file mode is 0640

  Scenario: A configuration file that is a symlink is written through, not replaced
    Given the config file is a symlink to a file containing:
      """
      [ui]
      language=en
      """
    When I set "language" in section "ui" to "fr"
    Then the operation succeeds
    And the config file is still a symlink and its target holds "language=fr" in section "ui"

  Scenario: Temporary files left by an interrupted save are removed at start up
    Given a config file containing:
      """
      [ui]
      language=en
      """
    And a stale temporary config file was left by an interrupted save
    And a recent temporary config file was left by an interrupted save
    When the workbench starts up
    Then the operation succeeds
    And the stale temporary config file is gone
    And the recent temporary config file still exists
    And the value of "language" in section "ui" is "en"

  Scenario Outline: One refused setting among several leaves the whole file untouched
    Given a config file containing:
      """
      [security]
      loggingEnabled=false

      [features]
      containersManagementTool=docker

      [limit]
      sessions=10

      [ui]
      language=en
      """
    When I set these settings together:
      | section  | key                      | value   |
      | security | loggingEnabled           | true    |
      | features | containersManagementTool | podman  |
      | <section> | <key>                   | <value> |
      | limit    | sessions                 | 25      |
      | ui       | language                 | fr      |
    Then the operation fails with <error>
    And the error message does not contain "<value>"
    And the config file is unchanged

    Examples:
      | section  | key                      | value                  | error                    |
      | limit    | sessions                 | 5000                   | an invalid value error   |
      | ui       | language                 | ../../escape           | an invalid value error   |
      | ui       | language                 | %(secret)s             | an invalid value error   |
      | ui       | theme                    | dark-secret            | a rejected setting error |
      | sidebar  | x                        | leaked-value           | a rejected setting error |
      | updates  | feedURL                  | http://evil.test       | a rejected setting error |
