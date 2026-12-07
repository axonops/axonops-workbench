# A connection request is checked before anything is sent to the cluster. A
# request that is refused never reaches the network.
#
# Isolation: the cluster is a scripted stand-in; no real Cassandra node is used.
Feature: Connecting to a Cassandra cluster
  As a workbench user
  I want a connection request to be checked before it is used
  So that a malformed request never reaches the network

  Background:
    Given a cluster that accepts connections

  Scenario: A valid request opens a session and reports the server version
    Given a connection request for host "db.example.com"
    When I connect
    Then the operation succeeds
    And I receive a session identifier and the server version "5.0.4"
    And the cluster was contacted at host "db.example.com" on port 9042
    And the cluster was given the default consistency "LOCAL_ONE"

  Scenario: The host name is matched in lower case
    Given a connection request for host "DB.Example.COM"
    When I connect
    Then the operation succeeds
    And the cluster was contacted at host "db.example.com" on port 9042

  Scenario Outline: A port from 1 to 65535 is passed to the cluster
    Given a connection request for host "db.example.com"
    And the request uses port <port>
    When I connect
    Then the operation succeeds
    And the cluster was contacted at host "db.example.com" on port <port>

    Examples:
      | port  |
      | 1     |
      | 9142  |
      | 65535 |

  Scenario Outline: A port outside 1 to 65535 is rejected
    Given a connection request for host "db.example.com"
    And the request uses port <port>
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | port   |
      | -1     |
      | 65536  |
      | 100000 |

  # The host is checked as it was sent, before it is lower-cased, and only
  # ASCII letters, digits and . _ : - [ ] % are accepted: other bytes are
  # refused, never rewritten.
  Scenario Outline: A host that is not a plain name is rejected
    Given a connection request for a host described as "<host>"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | host                            |
      | empty                           |
      | containing a space              |
      | containing a line break         |
      | of 254 characters               |
      | not valid UTF-8                 |
      | containing a non-breaking space |
      | containing an ideographic space |
      | containing a non-ASCII letter   |
      | containing a slash              |
      | containing an at sign           |

  Scenario Outline: An IPv6 literal or a host with a zone is accepted
    Given a connection request for host "<host>"
    When I connect
    Then the operation succeeds
    And the cluster was contacted at host "<contacted>" on port 9042

    Examples:
      | host         | contacted    |
      | [::1]        | [::1]        |
      | fe80::1%eth0 | fe80::1%eth0 |
      | db_1.example | db_1.example |

  Scenario: A host name of 253 characters is accepted
    Given a connection request for a host described as "of 253 characters"
    When I connect
    Then the operation succeeds

  Scenario Outline: A user name or password that is too long or malformed is rejected
    Given a connection request for host "db.example.com"
    And the request has a <field> described as "<value>"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | field    | value                 |
      | username | of 4097 characters    |
      | username | containing a NUL byte |
      | username | not valid UTF-8       |
      | password | of 4097 characters    |
      | password | containing a NUL byte |
      | password | not valid UTF-8       |

  Scenario: A password of 4096 characters is accepted
    Given a connection request for host "db.example.com"
    And the request has a password described as "of 4096 characters"
    When I connect
    Then the operation succeeds

  Scenario: The keyspace is passed to the cluster
    Given a connection request for host "db.example.com"
    And the request has the keyspace "my_keyspace"
    When I connect
    Then the operation succeeds
    And the cluster was given the keyspace "my_keyspace"

  Scenario Outline: A keyspace that is too long or malformed is rejected
    Given a connection request for host "db.example.com"
    And the request has a keyspace described as "<keyspace>"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | keyspace                |
      | of 257 bytes            |
      | containing a line break |
      | not valid UTF-8         |
      | containing a space      |
      | containing a quote      |
      | containing a hyphen     |

  Scenario: A keyspace of 256 bytes is accepted
    Given a connection request for host "db.example.com"
    And the request has a keyspace described as "of 256 bytes"
    When I connect
    Then the operation succeeds

  Scenario Outline: A default consistency level is accepted in any letter case
    Given a connection request for host "db.example.com"
    And the request has the consistency "<given>"
    When I connect
    Then the operation succeeds
    And the cluster was given the default consistency "<used>"

    Examples:
      | given        | used         |
      | quorum       | QUORUM       |
      | LOCAL_QUORUM | LOCAL_QUORUM |
      | each_quorum  | EACH_QUORUM  |
      | ALL          | ALL          |

  Scenario Outline: A consistency level that cannot be a session default is rejected
    Given a connection request for host "db.example.com"
    And the request has the consistency "<level>"
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | level        |
      | SERIAL       |
      | LOCAL_SERIAL |
      | banana       |

  Scenario Outline: A negative timeout is rejected
    Given a connection request for host "db.example.com"
    And the request has a <kind> timeout of -1 seconds
    When I connect
    Then the operation fails with a cql invalid request error
    And the cluster was not contacted

    Examples:
      | kind    |
      | connect |
      | request |

  Scenario: Vault credentials are refused rather than ignored
    Given a connection request for host "db.example.com"
    And the request names the Vault path "secret/cassandra/prod"
    When I connect
    Then the operation fails with a cql unsupported option error
    And the cluster was not contacted
