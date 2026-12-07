# A call is bounded in rows, text size and time, and nothing is truncated: a
# result over a cap is refused whole. Failures reach the web view as bare
# sentinel errors that carry no path, SQL or driver text.
#
# Isolation: each scenario has its own temporary folder and scripted database.
Feature: Credits limits and error reporting
  As a workbench user
  I want a damaged or oversized credits database to fail cleanly
  So that About cannot hang or exhaust memory

  Background:
    Given an empty workbench folder
    And a credits database file

  Scenario: A result with more rows than the limit is refused
    Given a result may have at most 10 rows
    And the database holds 11 credits
    When I ask for the credits
    Then the operation fails with a credits too large error
    And I receive no credits

  Scenario: A result with exactly the limit of rows is accepted
    Given a result may have at most 10 rows
    And the database holds 10 credits
    When I ask for the credits
    Then the operation succeeds
    And I receive 10 credits

  Scenario: A result with more text than the limit is refused
    Given a result may have at most 50 bytes of text
    And the database holds a license with 100 bytes of text
    When I ask for the licenses
    Then the operation fails with a credits too large error
    And I receive no licenses

  Scenario: A database that never answers is cut off at the time limit
    Given a call may take at most 200 milliseconds
    And the database never answers
    When I ask for the credits
    Then the operation fails with a deadline exceeded error

  Scenario: A cancelled call is not run
    Given the request is made with an already cancelled context
    When I ask for the credits
    Then the operation fails with a cancelled error
    And the database was never opened

  Scenario Outline: A locked database is reported as busy
    Given the database reports the SQLite result code <code>
    When I ask for the credits
    Then the operation fails with a database busy error

    Examples:
      | code |
      | 5    |
      | 6    |
      | 261  |

  Scenario: Any other database failure is unavailable and says nothing about the system
    Given the database fails with the message "file is not a database /private/path/credits.db"
    When I ask for the credits
    Then the operation fails with a credits unavailable error
    And the error is a bare sentinel
    And the error text does not mention "/private/path"

  Scenario: A missing file error says nothing about the system either
    Given there is no credits database file
    When I ask for the licenses
    Then the error is a bare sentinel
    And the error text does not mention the folder of the database
