# Problems before the tunnel is ready: the SSH server is not there, does not
# answer, or the caller gives up. Each ends with a sentinel error and leaves
# no tunnel slot or goroutine behind.
#
# The ready timeout (connect, handshake and sign-in together) and the forward
# timeout (opening the channel to the destination) come from the app config in
# milliseconds. The smallest value the tunnels honour is 1000.
#
# Isolation: servers live on 127.0.0.1 and are stopped by the After hook.
# The @serial scenario compares the process-wide goroutine count before and
# after, so it must not run alongside other scenarios (the suite runs them
# sequentially).
Feature: SSH tunnel connection failures
  As a workbench user
  I want a clear failure when the SSH server cannot be used
  So that I know whether to fix the host, the network or my credentials

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And I sign in with the password "correct horse"

  Scenario: An SSH server that is not listening is reported as unreachable
    Given at most 1 tunnel may be open
    And I ask for a tunnel through an SSH server that is not listening
    When I open the tunnel
    Then the operation fails with a connection error
    And no tunnel was created
    And a tunnel can then be opened through the working SSH server

  Scenario: A server that does not speak SSH fails the handshake
    Given a server that answers with something other than SSH and hangs up
    And I ask for a tunnel through the non-SSH server
    When I open the tunnel
    Then the operation fails with a handshake error
    And no tunnel was created

  Scenario: A server that never answers the handshake times out
    Given a server that accepts connections but never speaks SSH
    And the ready timeout is 1000 milliseconds
    And I ask for a tunnel through the silent server
    When I open the tunnel
    Then the operation fails with a timeout error
    And the attempt ended within 5 seconds
    And no tunnel was created

  Scenario: A destination that never answers times out
    Given the SSH server never answers requests to reach the destination
    And the forward timeout is 1000 milliseconds
    When I open the tunnel
    Then the operation fails with a timeout error
    And the attempt ended within 5 seconds
    And no tunnel was created

  Scenario: A context that is already cancelled aborts before connecting
    Given the request is made with an already cancelled context
    When I open the tunnel
    Then the operation fails with a cancelled error
    And the SSH server saw no connection attempt

  Scenario: Cancelling while connecting aborts the attempt and frees the slot
    Given at most 1 tunnel may be open
    And a server that accepts connections but never speaks SSH
    When I start opening a tunnel to the silent server
    And I cancel the pending open
    Then the pending open fails with a cancelled error
    And a tunnel can then be opened through the working SSH server

  @serial
  Scenario: Closing all tunnels aborts one that is still connecting
    Given a server that accepts connections but never speaks SSH
    And I open the tunnel
    When I start opening a tunnel to the silent server
    And I close all tunnels
    Then the pending open fails with a shut down tunnels error
    And the first tunnel's local port no longer accepts connections
    And every goroutine started for the tunnels has ended
