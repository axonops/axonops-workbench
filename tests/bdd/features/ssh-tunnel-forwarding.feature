# Once the SSH server has been reached and the destination answers through
# it, the tunnel listens on this machine and forwards every connection to the
# destination. The local listener must never be reachable from the network.
#
# Isolation: servers live on 127.0.0.1 and are stopped by the After hook.
# Safe to run in parallel.
Feature: SSH tunnel forwarding
  As a workbench user
  I want the database client to talk to a local port that is tunnelled to the destination
  So that the connection works as if the database were local

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And I sign in with the password "correct horse"

  Scenario: Data goes through the tunnel and back
    When I open the tunnel
    Then data sent through the tunnel's local port comes back from the destination

  Scenario: Several connections can use the tunnel one after another
    When I open the tunnel
    Then data sent through the tunnel's local port comes back from the destination
    And data sent through the tunnel's local port comes back from the destination

  Scenario: Several connections can use the tunnel at the same time
    When I open the tunnel
    And I open connection "first" to the tunnel's local port
    And I open connection "second" to the tunnel's local port
    Then connection "first" gets its data back
    And connection "second" gets its data back

  Scenario: The local port is open to this machine only
    When I open the tunnel
    Then the tunnel's local port is reachable on 127.0.0.1
    And the tunnel's local port is not reachable on any other address of this machine

  Scenario: A destination that refuses the connection fails the open
    Given the destination service is not running
    When I open the tunnel
    Then the operation fails with a destination unreachable error
    And no tunnel was created

  Scenario: A destination the SSH server will not forward to fails the open
    When I ask for a tunnel to destination port 1
    And I open the tunnel
    Then the operation fails with a destination unreachable error
    And no tunnel was created

  Scenario: Each tunnel gets its own port and identifier
    When I open 2 tunnels
    Then the tunnels have different local ports and identifiers
