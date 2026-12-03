# The About dialog shows third-party credits and license texts read from a
# read-only database shipped with the app. The web view can only ask for the
# two lists; it supplies no SQL, no path and no parameter.
#
# Limits of this suite: the real SQLite driver (modernc.org/sqlite) is not
# part of the module yet, so these scenarios run against a scripted database
# connection injected through the public opener option. They check what the
# service returns and which statements it runs, not SQLite itself: the real
# ORDER BY, enforcement of read-only mode, a file that is not a database and
# a really locked database are covered only by credits/real_test.go once the
# driver is linked (go test -tags modernc_sqlite).
#
# Isolation: each scenario has its own temporary folder and its own scripted
# database. Safe to run in parallel.
Feature: Third-party credits and licenses
  As a workbench user
  I want to read the credits and license texts in the About dialog
  So that I know which open source software the workbench is built on

  Background:
    Given an empty workbench folder
    And a credits database file

  Scenario: Credits are returned with all their fields
    Given the database holds these credits:
      | name   | license    | repository            | content   |
      | alpha  | MIT        | https://example.org/a | text of a |
      | beta   | Apache-2.0 | https://example.org/b | text of b |
    When I ask for the credits
    Then the operation succeeds
    And I receive these credits:
      | name   | license    | repository            | content   |
      | alpha  | MIT        | https://example.org/a | text of a |
      | beta   | Apache-2.0 | https://example.org/b | text of b |

  Scenario: Licenses are returned with all their fields
    Given the database holds these licenses:
      | code    | name       | content   |
      | Apache2 | Apache 2.0 | full text |
    When I ask for the licenses
    Then the operation succeeds
    And I receive these licenses:
      | code    | name       | content   |
      | Apache2 | Apache 2.0 | full text |

  Scenario: Missing values and binary text come back as text
    Given the database holds a credit "gamma" under "MIT" with no repository and the content stored as binary "binary text"
    When I ask for the credits
    Then I receive these credits:
      | name  | license | repository | content    |
      | gamma | MIT     |            | binary text |

  Scenario: No credits is an empty list, not nothing
    When I ask for the credits
    Then the operation succeeds
    And the credits are sent to the web view as an empty list

  Scenario: No licenses is an empty list, not nothing
    When I ask for the licenses
    Then the operation succeeds
    And the licenses are sent to the web view as an empty list

  Scenario: The service only reads, with fixed statements
    When I ask for the credits
    And I ask for the licenses
    Then the database ran only read-only statements without parameters
    And the database was opened read-only

  Scenario: Asking again after a failure reopens the database
    Given the database fails once with an unexpected error
    And I ask for the credits
    And the operation fails with a credits unavailable error
    When I ask for the credits
    Then the operation succeeds
