# A connection can go through an SSH tunnel that is already open. The session
# then talks to the local end of the tunnel, whatever host and port the request
# names, and nothing about that local end is reported back.
Feature: Connecting through an SSH tunnel
  As a workbench user
  I want a connection to use the SSH tunnel I opened for it
  So that a cluster behind a bastion host can be reached

  Background:
    Given a cluster that accepts connections

  Scenario: An open tunnel is resolved to its local port
    Given the SSH tunnel "tunnel-1" is open on local port 45001
    And a connection request for host "10.0.0.5"
    And the request uses port 9042
    And the request names the tunnel "tunnel-1"
    When I connect
    Then the operation succeeds
    And the cluster was contacted at host "127.0.0.1" on port 45001

  Scenario: A request that names only a tunnel needs no host
    Given the SSH tunnel "tunnel-1" is open on local port 45002
    And a connection request that names only the tunnel "tunnel-1"
    When I connect
    Then the operation succeeds
    And the cluster was contacted at host "127.0.0.1" on port 45002

  Scenario: A tunnel that is not open is reported
    Given the SSH tunnel "tunnel-2" is not open
    And a connection request that names only the tunnel "tunnel-2"
    When I connect
    Then the operation fails with a cql tunnel error
    And the cluster was not contacted

  Scenario: A tunnel is refused when the application cannot resolve tunnels
    Given a connection request that names only the tunnel "tunnel-1"
    When I connect
    Then the operation fails with a cql tunnel error
    And the cluster was not contacted

  Scenario Outline: A tunnel that reports an unusable port is reported as unavailable
    Given the SSH tunnel "tunnel-3" is open on local port <port>
    And a connection request that names only the tunnel "tunnel-3"
    When I connect
    Then the operation fails with a cql tunnel error
    And the cluster was not contacted

    Examples:
      | port  |
      | 0     |
      | 65536 |

  Scenario Outline: A tunnel ID that is not a plain ID is rejected
    Given the application can resolve SSH tunnels
    And a connection request that names only the tunnel "<id>"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | id       |
      | a/b      |
      | team:one |

  Scenario: The host and port of a tunnelled request are not checked
    Given the SSH tunnel "tunnel-1" is open on local port 45001
    And a connection request for a host described as "containing a space"
    And the request uses port 99999
    And the request names the tunnel "tunnel-1"
    When I connect
    Then the operation succeeds
    And the cluster was contacted at host "127.0.0.1" on port 45001
