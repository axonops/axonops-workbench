# The number of tunnels and the number of connections one tunnel carries are
# capped, so a runaway web view cannot exhaust file descriptors. The default
# tunnel cap is 16. A tunnel that is still connecting counts against it.
#
# Isolation: servers live on 127.0.0.1 and are stopped by the After hook.
Feature: SSH tunnel limits
  As a workbench user
  I want a bound on how many tunnels and connections can be created
  So that a bug cannot exhaust the machine's resources

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And I sign in with the password "correct horse"

  Scenario: At most 16 tunnels can be open at once
    Given I open 16 tunnels
    When I open the tunnel
    Then the operation fails with a too many tunnels error

  Scenario: Closing a tunnel makes room for another
    Given I open 16 tunnels
    And I close the first tunnel
    When I open the tunnel
    Then the operation succeeds

  Scenario: A tunnel still connecting holds a slot
    Given at most 1 tunnel may be open
    And a server that accepts connections but never speaks SSH
    When I start opening a tunnel to the silent server
    Then opening another tunnel fails with a too many tunnels error
    When I close all tunnels
    Then the pending open fails with a shut down tunnels error

  Scenario: A tunnel carries only the configured number of connections at a time
    Given each tunnel may carry 1 connection at a time
    And I open the tunnel
    And I open connection "first" to the tunnel's local port
    And connection "first" gets its data back
    When I open connection "second" to the tunnel's local port
    Then connection "second" is closed by the tunnel
    And connection "first" gets its data back

  Scenario: A connection slot is freed when its connection ends
    Given each tunnel may carry 1 connection at a time
    And I open the tunnel
    And I open connection "first" to the tunnel's local port
    And connection "first" gets its data back
    When I close connection "first"
    Then a new connection to the tunnel's local port eventually gets its data back
