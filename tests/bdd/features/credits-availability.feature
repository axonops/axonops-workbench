# The credits database is a file the shell points the service at. The service
# reports each way the file can be unusable as a distinct sentinel error and
# never exposes the path or the driver's text.
#
# Limits of this suite: the SQLite driver is not linked in this build, so
# "no driver" is the real behaviour of the default opener. A file that is not
# a database cannot be told apart from that here (both are "unavailable"); the
# real-driver tests in credits/real_test.go cover the difference.
#
# Isolation: each scenario has its own temporary folder.
Feature: Availability of the credits database
  As a workbench user
  I want the About dialog to say clearly when credits cannot be shown
  So that a missing or broken file does not crash or confuse the app

  Background:
    Given an empty workbench folder

  Scenario: A missing database is reported as not found without opening anything
    Given there is no credits database file
    When I ask for the credits
    Then the operation fails with a credits not found error
    And the database was never opened

  Scenario: A database installed later is picked up
    Given there is no credits database file
    And I ask for the licenses
    And the operation fails with a credits not found error
    When a credits database file is installed
    And I ask for the licenses
    Then the operation succeeds

  Scenario: A folder where the database should be is unavailable
    Given a folder stands where the credits database should be
    When I ask for the credits
    Then the operation fails with a credits unavailable error
    And the database was never opened

  Scenario: A link where the database should be is unavailable
    Given a link stands where the credits database should be
    When I ask for the credits
    Then the operation fails with a credits unavailable error
    And the database was never opened

  Scenario: Without an SQLite driver the database is unavailable
    Given a credits database file
    And the credits service uses the default database opener
    When I ask for the credits
    Then the operation fails with a credits unavailable error

  Scenario: A database that cannot be opened is unavailable
    Given a credits database file
    And the database cannot be opened
    When I ask for the licenses
    Then the operation fails with a credits unavailable error

  Scenario: Calls after the service was closed are refused
    Given a credits database file
    And the database holds these licenses:
      | code | name | content |
      | MIT  | MIT  | text    |
    And I ask for the licenses
    When the credits service is closed
    And I ask for the licenses
    Then the operation fails with a shut down credits error

  Scenario: Closing the credits service twice is harmless
    Given a credits database file
    And I ask for the licenses
    When the credits service is closed
    And the credits service is closed
    Then the operation succeeds
