# Credentials come from the request, from the keychain slot of a saved
# connection, or not at all. They are used for one connection and never kept.
#
# Isolation: the keychain is an in-memory stand-in; the real one is never read.
Feature: Credentials of a Cassandra connection
  As a workbench user
  I want the right credentials to reach the cluster, and only there
  So that a saved connection works without retyping and nothing leaks

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"

  Scenario: Credentials in the request are passed to the cluster
    Given the request has the username "alice" and the password "alice-pass"
    When I connect
    Then the operation succeeds
    And the cluster was given the username "alice" and the password "alice-pass"

  Scenario: A cluster without authentication is reached without credentials
    When I connect
    Then the operation succeeds
    And the cluster was given no credentials

  Scenario: Saved credentials are read from the keychain slot of the connection
    Given the keychain holds secrets for connection "conn-1" with username "bob" and password "bob-pass"
    And the request names the saved secrets "conn-1"
    When I connect
    Then the operation succeeds
    And the cluster was given the username "bob" and the password "bob-pass"

  Scenario: Explicit credentials win over saved ones
    Given the keychain holds secrets for connection "conn-1" with username "bob" and password "bob-pass"
    And the request names the saved secrets "conn-1"
    And the request has the username "alice" and the password "alice-pass"
    When I connect
    Then the operation succeeds
    And the cluster was given the username "alice" and the password "alice-pass"
    And the keychain was not read

  Scenario: A saved password completes an explicit user name
    Given the keychain holds secrets for connection "conn-1" with username "bob" and password "bob-pass"
    And the request names the saved secrets "conn-1"
    And the request has the username "alice"
    When I connect
    Then the operation succeeds
    And the cluster was given the username "alice" and the password "bob-pass"

  Scenario: Saved secrets that do not exist are reported
    Given the application can read saved connection secrets
    And the request names the saved secrets "never-saved"
    When I connect
    Then the operation fails with a cql credentials error
    And the cluster was not contacted

  Scenario Outline: Saved secrets that cannot be used are reported
    Given the keychain holds saved secrets described as "<content>" for connection "conn-1"
    And the request names the saved secrets "conn-1"
    When I connect
    Then the operation fails with a cql credentials error
    And the cluster was not contacted

    Examples:
      | content                            |
      | not json                           |
      | holding a NUL byte in the password |

  Scenario: Saved secrets without a password give a user name alone
    Given the keychain holds saved secrets described as "missing the password" for connection "conn-1"
    And the request names the saved secrets "conn-1"
    When I connect
    Then the operation succeeds
    And the cluster was given the username "bob" and the password ""

  Scenario: A keychain failure is reported without its text
    Given the keychain fails with the message "secret service down for conn-1"
    And the request names the saved secrets "conn-1"
    When I connect
    Then the operation fails with a cql credentials error
    And the error text does not mention "secret service"

  Scenario: Saved secrets cannot be used when the application has no keychain
    Given the request names the saved secrets "conn-1"
    When I connect
    Then the operation fails with a cql credentials error
    And the cluster was not contacted

  Scenario Outline: A saved connection ID that is not a plain ID is rejected
    Given the application can read saved connection secrets
    And the request names the saved secrets "<id>"
    When I connect
    Then the operation fails with a cql invalid request error
    And the keychain was not read

    Examples:
      | id       |
      | a/b      |
      | team:one |

  Scenario Outline: A refusal by the cluster is reported as a bare error
    Given the cluster fails to open sessions with <kind>
    When I connect
    Then the operation fails with <kind>

    Examples:
      | kind                      |
      | a cql authentication error |
      | a cql tls error            |
      | a cql connect error        |

  Scenario: Credentials found in the environment are refused when the request has none
    Given the user's environment holds Cassandra credentials
    When I connect
    Then the operation fails with a cql ambient credentials error

  Scenario: Complete credentials in the request avoid the environment ones
    Given the user's environment holds Cassandra credentials
    And the request has the username "alice" and the password "alice-pass"
    When I connect
    Then the operation succeeds

  Scenario: Only half of the credentials is not enough when the environment holds some
    Given the user's environment holds Cassandra credentials
    And the request has the username "alice"
    When I connect
    Then the operation fails with a cql ambient credentials error

  Scenario: Complete saved credentials avoid the environment ones
    Given the user's environment holds Cassandra credentials
    And the keychain holds secrets for connection "conn-1" with username "bob" and password "bob-pass"
    And the request names the saved secrets "conn-1"
    When I connect
    Then the operation succeeds
