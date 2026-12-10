# Errors, results and the session log reach the web view or disk. They carry
# the service's own words and never the host, the credentials, the port of an
# SSH tunnel or the position inside a paged result.
Feature: Nothing sensitive is returned or logged
  As a workbench user
  I want my credentials and my network layout kept out of errors and logs
  So that sharing a log or a screenshot does not leak them

  Background:
    Given a cluster that accepts connections
    And the application keeps a session log

  Scenario: A successful connection logs neither the host nor the credentials
    Given a connection request for host "db.example.com"
    And the request has the username "alice" and the password "alice-pass"
    When I connect
    Then the operation succeeds
    And the session log has entries
    And the session log never mentions "db.example.com"
    And the session log never mentions "alice"
    And the session log never mentions "alice-pass"
    And nothing returned to the web view mentions "alice-pass"

  Scenario: A failed connection logs and reports neither the host nor the credentials
    Given a connection request for host "db.example.com"
    And the request has the username "alice" and the password "alice-pass"
    And the cluster fails to open sessions with a cql authentication error mentioning the host and the password
    When I connect
    Then the operation fails with a cql authentication error
    And the session log has entries
    And the session log never mentions "db.example.com"
    And the session log never mentions "alice-pass"
    And nothing returned to the web view mentions "db.example.com"
    And nothing returned to the web view mentions "alice-pass"

  Scenario: The local port of an SSH tunnel is not reported or logged
    Given the SSH tunnel "tunnel-1" is open on local port 45123
    And a connection request that names only the tunnel "tunnel-1"
    When I connect
    Then the operation succeeds
    And the session log never mentions "45123"
    And the session log never mentions "127.0.0.1"
    And nothing returned to the web view mentions "45123"

  Scenario: A failure through an SSH tunnel does not report its local port
    Given the SSH tunnel "tunnel-1" is open on local port 45123
    And a connection request that names only the tunnel "tunnel-1"
    And the cluster fails to open sessions with a cql connect error mentioning the host and the password
    When I connect
    Then the operation fails with a cql connect error
    And the session log never mentions "45123"
    And nothing returned to the web view mentions "45123"

  Scenario: Saved credentials are not reported when the keychain fails
    Given a connection request for host "db.example.com"
    And the keychain fails with the message "backend refused alice-pass"
    And the request names the saved secrets "conn-1"
    When I connect
    Then the operation fails with a cql credentials error
    And nothing returned to the web view mentions "alice-pass"
    And the session log never mentions "alice-pass"

  Scenario: A request refused by the cluster midway does not report where it was
    Given a connection request for host "db.example.com"
    And I connect
    And the statement "SELECT * FROM big" returns 250 rows
    And I execute "SELECT * FROM big"
    And the cluster loses the connection on the next page request
    When I fetch the next page
    Then the operation fails with a cql request failed error
    And the error text does not mention "10.1.2.3"
    And nothing returned to the web view mentions "page-state"

  Scenario: Closing a session logs nothing about its target
    Given a connection request for host "db.example.com"
    And I connect
    When I close the session
    Then the operation succeeds
    And the session log never mentions "db.example.com"
