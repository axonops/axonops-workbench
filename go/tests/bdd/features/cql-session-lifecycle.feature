# A session is opened by Connect and named by the opaque identifier it returns.
# The number of sessions is capped, and every way of ending one releases it at
# the cluster.
Feature: Lifecycle of Cassandra sessions
  As a workbench user
  I want sessions to be opened, limited and closed predictably
  So that connections to the cluster are never leaked

  Background:
    Given a cluster that accepts connections
    And a connection request for host "db.example.com"

  Scenario: A new session is idle and reports the server version
    Given the cluster runs Cassandra version "4.1.3"
    When I connect
    And I ask for the status of the session
    Then the session is idle
    And the session reports the server version "4.1.3"

  Scenario: At most 16 sessions can be open
    When I connect 16 sessions
    Then the operation succeeds
    And 16 sessions are open at the cluster
    When I connect
    Then the operation fails with a cql too many sessions error
    And 16 sessions are open at the cluster

  Scenario: Closing a session frees its place
    Given I connect 16 sessions
    When I close the session
    And I connect
    Then the operation succeeds
    And 16 sessions are open at the cluster

  Scenario: Closing a session closes it at the cluster and forgets its identifier
    Given I connect
    When I close the session
    Then the operation succeeds
    And 0 sessions are open at the cluster
    When I ask for the status of the session
    Then the operation fails with a cql unknown session error

  Scenario: A session cannot be closed twice
    Given I connect
    And I close the session
    When I close the session
    Then the operation fails with a cql unknown session error

  Scenario: Closing all sessions closes them at the cluster
    Given I connect 3 sessions
    When I close all sessions
    Then the operation succeeds
    And 0 sessions are open at the cluster

  Scenario: Closing all sessions when none is open is not an error
    When I close all sessions
    Then the operation succeeds

  Scenario: Shutting down closes every session and refuses new ones
    Given I connect 2 sessions
    When the application shuts down
    Then 0 sessions are open at the cluster
    When I connect
    Then the operation fails with a cql shut down error

  Scenario Outline: After shutdown every call on a session reports the shutdown
    Given I connect
    And the application shuts down
    When I call "<method>" on the session
    Then the operation fails with a cql shut down error

    Examples:
      | method      |
      | Execute     |
      | NextPage    |
      | Cancel      |
      | Status      |
      | Keyspaces   |
      | Metadata    |
      | Tables      |
      | Objects     |
      | Table       |
      | DDL         |
      | Trace       |
      | UseKeyspace |

  Scenario Outline: Every call on a session that does not exist is refused
    Given I refer to a session that does not exist
    When I call "<method>" on the session
    Then the operation fails with a cql unknown session error

    Examples:
      | method      |
      | Execute     |
      | NextPage    |
      | Cancel      |
      | Close       |
      | Status      |
      | Keyspaces   |
      | Metadata    |
      | Tables      |
      | Objects     |
      | Table       |
      | DDL         |
      | Trace       |
      | UseKeyspace |

  Scenario: Testing a connection reports the cluster and leaves no session behind
    Given the cluster runs Cassandra version "4.1.3"
    When I test the connection
    Then the operation succeeds
    And the connection test reports version "4.1.3" and the data centers "dc1,dc2"
    And 0 sessions are open at the cluster

  Scenario: Testing a connection to an unreachable cluster is reported
    Given the cluster fails to open sessions with a cql connect error
    When I test the connection
    Then the operation fails with a cql connect error

  Scenario: Switching the keyspace keeps the session
    Given I connect
    When I switch the session to keyspace "shop"
    Then the operation succeeds
    When I ask for the status of the session
    Then the session is idle

  Scenario: A keyspace the server refuses leaves the session usable
    Given I connect
    And the cluster refuses the keyspace change with code 8704 and the message "Keyspace 'nope' does not exist"
    When I switch the session to keyspace "nope"
    Then the operation fails with a cql request failed error
    When I ask for the status of the session
    Then the session is idle
    And 1 sessions are open at the cluster

  Scenario: A failed reconnection when switching the keyspace removes the session
    Given I connect
    And the cluster cannot reconnect when the keyspace changes
    When I switch the session to keyspace "shop"
    Then the operation fails with a cql request failed error
    And 0 sessions are open at the cluster
    When I ask for the status of the session
    Then the operation fails with a cql unknown session error

  Scenario: A removed session frees its place
    Given I connect 16 sessions
    And the cluster cannot reconnect when the keyspace changes
    And I switch the session to keyspace "shop"
    When I connect
    Then the operation succeeds

  Scenario Outline: A keyspace to switch to that is malformed is rejected
    Given I connect
    When I switch the session to a keyspace described as "<keyspace>"
    Then the operation fails with a cql invalid request error

    Examples:
      | keyspace                |
      | of 257 bytes            |
      | containing a line break |
      | not valid UTF-8         |
      | containing a space      |
      | containing a quote      |

  Scenario: A call made after the web view gave up never reaches the cluster
    Given the web view call is already cancelled
    When I connect
    Then the operation fails with a cql canceled error
    And the cluster was not contacted

  Scenario: A cluster that does not answer in time is reported and its late session is closed
    Given no call may take longer than 100 milliseconds
    And the cluster holds new connections until they are released
    When I connect
    Then the operation fails with a cql timeout error
    When the held connections are released
    Then the late session is closed

  Scenario Outline: A driver failure reaches the web view as a bare error
    Given the request has the username "alice" and the password "alice-pass"
    And the cluster fails to open sessions with <kind> mentioning the host and the password
    When I connect
    Then the operation fails with <kind>
    And the error text does not mention "db.example.com"
    And the error text does not mention "alice-pass"

    Examples:
      | kind                       |
      | a cql connect error        |
      | a cql authentication error |
      | a cql tls error            |

  Scenario: A driver failure of an unknown kind is reported as a failed request
    Given the request has the username "alice" and the password "alice-pass"
    And the cluster fails to open sessions with an unexpected error mentioning the host and the password
    When I connect
    Then the operation fails with a cql request failed error
    And the error text does not mention "db.example.com"
    And the error text does not mention "alice-pass"
