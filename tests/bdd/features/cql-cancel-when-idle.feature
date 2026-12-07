# Cancel is the one call allowed on a busy session; on an idle one it is a no-op.
Feature: Cancelling when nothing is running
  As a workbench user
  I want a cancel that arrives late to be harmless
  So that pressing Stop after a statement finished does nothing

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"
    And I connect

  Scenario: Cancel on an idle session reports that nothing was running
    When I cancel the running statement
    Then the operation succeeds
    And the cancel call reports that nothing was running

  Scenario: Cancel on an unknown session is refused
    Given I refer to a session that does not exist
    When I cancel the running statement
    Then the operation fails with a cql unknown session error
