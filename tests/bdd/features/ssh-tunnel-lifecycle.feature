# A tunnel is named by an opaque identifier. Its status says whether it is
# open or lost, closing it releases the port, the slot and every goroutine it
# started, and a tunnel whose SSH connection dropped is reported as lost but
# keeps its slot until it is closed so the web view can see the loss.
#
# Waits: whether a dropped connection has been noticed and whether the OS has
# released a port cannot be observed through a call that returns when it
# happens, so those steps poll (bounded to 10 seconds) instead of sleeping a
# fixed time.
# Isolation: servers live on 127.0.0.1 and are stopped by the After hook.
# Scenarios tagged @serial compare the process-wide goroutine count before
# and after, so another scenario running at the same time would disturb them:
# they must run one at a time (the suite runs scenarios sequentially).
Feature: SSH tunnel lifecycle
  As a workbench user
  I want to see whether a tunnel is up and to close it
  So that ports and connections do not pile up behind my back

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And I sign in with the password "correct horse"

  Scenario: An open tunnel reports its state and local port
    Given I open the tunnel
    When I ask for the status of the tunnel
    Then the operation succeeds
    And the tunnel is reported as "open" on its local port

  Scenario: Asking about a tunnel that does not exist is refused
    When I ask for the status of the tunnel "no-such-tunnel"
    Then the operation fails with an unknown tunnel error

  @serial
  Scenario: Closing a tunnel releases its port and its goroutines
    Given I open the tunnel
    When I close the tunnel
    Then the operation succeeds
    And the tunnel's local port no longer accepts connections
    And every goroutine started for the tunnels has ended

  Scenario: A closed tunnel is forgotten
    Given I open the tunnel
    And I close the tunnel
    When I ask for the status of the tunnel
    Then the operation fails with an unknown tunnel error

  Scenario: Closing a tunnel twice is refused the second time
    Given I open the tunnel
    And I close the tunnel
    When I close the tunnel
    Then the operation fails with an unknown tunnel error

  Scenario: Closing a tunnel that does not exist is refused
    When I close the tunnel "no-such-tunnel"
    Then the operation fails with an unknown tunnel error

  Scenario: Closing one tunnel leaves the others working
    Given I open 2 tunnels
    When I close the first tunnel
    Then the first tunnel's local port no longer accepts connections
    And the second tunnel still carries data

  @serial
  Scenario: Closing all tunnels releases every port and goroutine
    Given I open 3 tunnels
    When I close all tunnels
    Then the operation succeeds
    And none of the tunnels' local ports accepts connections
    And every goroutine started for the tunnels has ended
    And asking for the status of any of the tunnels fails with an unknown tunnel error

  Scenario: Closing all tunnels with none open succeeds
    When I close all tunnels
    Then the operation succeeds

  Scenario: Closing a tunnel ends the connections it carries
    Given I open the tunnel
    And I open connection "busy" to the tunnel's local port
    And connection "busy" gets its data back
    When I close the tunnel
    Then connection "busy" is closed by the tunnel

  @serial
  Scenario: A tunnel whose server dropped it is reported as lost
    Given at most 1 tunnel may be open
    And I open the tunnel
    When the SSH server drops every connection
    Then the tunnel is eventually reported as "lost"
    And the tunnel's local port eventually no longer accepts connections
    And opening another tunnel fails with a too many tunnels error
    When I close the tunnel
    Then the operation succeeds
    And every goroutine started for the tunnels has ended

  @serial
  Scenario: A server that stops answering keepalives makes the tunnel lost
    Given keepalives are sent every 50 milliseconds and must be answered within 100 milliseconds
    And the SSH server never answers keepalives
    And I open the tunnel
    Then the tunnel is eventually reported as "lost"
    When I close the tunnel
    Then every goroutine started for the tunnels has ended

  Scenario: No tunnel can be opened after the tunnels were shut down
    When the application shuts the tunnels down
    And I open the tunnel
    Then the operation fails with a shut down tunnels error
