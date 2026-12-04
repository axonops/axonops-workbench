# A session runs one call at a time. A second call is refused as busy rather
# than queued; Cancel and Close are the only ways to stop the running one.
Feature: One call at a time per session, and cancellation
  As a workbench user
  I want to stop a statement that takes too long
  So that a slow query never locks me out of my session

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"
    And the statement "SELECT * FROM slow" never finishes until released
    And the statement "SELECT * FROM t" returns 3 rows
    And I connect
    And I start executing "SELECT * FROM slow" and wait until the cluster is working on it

  Scenario: A session that is running a statement reports itself busy
    When I ask for the status of the session
    Then the session is busy

  Scenario: A second statement on a busy session is refused
    When I execute "SELECT * FROM t"
    Then the operation fails with a cql busy error

  Scenario Outline: Any other call that uses the session is refused while it is busy
    When I call "<method>" on the session
    Then the operation fails with a cql busy error

    Examples:
      | method      |
      | Execute     |
      | Keyspaces   |
      | Metadata    |
      | Tables      |
      | Objects     |
      | Table       |
      | DDL         |
      | Trace       |
      | UseKeyspace |

  Scenario: A refused call does not disturb the running statement
    Given I execute "SELECT * FROM t"
    When I release the running statement
    Then the running statement completes with 0 rows

  Scenario: Another session is not affected by a busy one
    Given I connect
    When I execute "SELECT * FROM t"
    Then I receive 3 rows

  Scenario: Cancel stops the running statement
    When I cancel the running statement
    Then the operation succeeds
    And the cancel call reports that a statement was running
    And the running statement ends with a cql canceled error

  Scenario: A session can be used again after a cancel
    Given I cancel the running statement
    And the running statement ends with a cql canceled error
    And I wait for the session to become idle
    When I execute "SELECT * FROM t"
    Then I receive 3 rows

  Scenario: Closing the session stops the running statement
    When I close the session
    Then the operation succeeds
    And the running statement ends with a cql canceled error
    And 0 sessions are open at the cluster

  Scenario: Shutting down stops the running statement
    When the application shuts down
    Then the running statement ends with a cql canceled error
