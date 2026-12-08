# The query editor sends DESCRIBE and USE down the same channel as CQL. The
# cluster has no DESCRIBE grammar in this path, so they are answered here from
# what the cqlai service can read: the keyspace and object lists and the CREATE
# statements. Lists are laid out as cqlsh prints them, names that do not exist
# are answered in the words of cqlsh, and what the service cannot produce is a
# fixed "not available in this build" text, never a syntax error from the
# server. USE switches the session through the service and is remembered, so
# unqualified names in later commands mean that keyspace. Only a statement that
# starts with DESCRIBE, DESC or USE is one: the same words inside a string or a
# comment are CQL.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: DESCRIBE and USE behind pty:command
  As a workbench user
  I want DESCRIBE and USE to work in the query editor
  So that I can read the schema and change keyspace as I did in cqlsh

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the cluster is named "Shop Cluster" and uses the partitioner "org.apache.cassandra.dht.Murmur3Partitioner"
    And the cluster has these keyspaces:
      | name   | virtual |
      | shop   | no      |
      | Mixed  | no      |
      | system | no      |
    And the keyspace "shop" has these tables:
      | name      | virtual |
      | orders    | no      |
      | customers | no      |
    And the keyspace "system" has these tables:
      | name  | virtual |
      | local | no      |
    And the keyspace "shop" holds these objects:
      | kind       | name       |
      | types      | address    |
      | indexes    | orders_idx |
      | views      | by_day     |
      | functions  | f1         |
      | aggregates | agg        |
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}

  Scenario Outline: A description is answered from the service and never sent to the cluster as CQL
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to true
    And the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "<message>"
    And the reply on "pty:data:connection-aaaa111111" has "blockID" equal to "blk1"
    And the cluster ran no statement

    Examples:
      | command                                     | message                                          |
      | "DESCRIBE KEYSPACES"                        | Mixed   shop    system                           |
      | "desc keyspaces;"                           | Mixed   shop    system                           |
      | "DESCRIBE SCHEMA"                           | DDL kind=cluster keyspace= name=                 |
      | "DESCRIBE KEYSPACE shop"                    | DDL kind=keyspace keyspace=shop name=            |
      | "DESCRIBE KEYSPACE \"Mixed\""               | DDL kind=keyspace keyspace=Mixed name=           |
      | "DESCRIBE shop"                             | DDL kind=keyspace keyspace=shop name=            |
      | "DESCRIBE TABLE shop.orders;"               | DDL kind=tables keyspace=shop name=orders        |
      | "describe table SHOP.Orders"                | DDL kind=tables keyspace=shop name=orders        |
      | "DESCRIBE shop.orders"                      | DDL kind=tables keyspace=shop name=orders        |
      | "DESCRIBE TYPE shop.address"                | DDL kind=types keyspace=shop name=address        |
      | "DESCRIBE INDEX shop.orders_idx"            | DDL kind=indexes keyspace=shop name=orders_idx   |
      | "DESCRIBE MATERIALIZED VIEW shop.by_day"    | DDL kind=views keyspace=shop name=by_day         |
      | "DESCRIBE FUNCTION shop.f1"                 | DDL kind=functions keyspace=shop name=f1         |
      | "DESCRIBE AGGREGATE shop.agg"               | DDL kind=aggregates keyspace=shop name=agg       |
      | "-- schema\\nDESCRIBE KEYSPACES"             | Mixed   shop    system                           |

  Scenario: The cluster is described by its name and partitioner
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"DESCRIBE CLUSTER","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.identifier" equal to "DESCRIBE"
    And the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Cluster: Shop Cluster\nPartitioner: Murmur3Partitioner"
    And the cluster ran only the statement "SELECT cluster_name, partitioner FROM system.local"

  Scenario: Without a current keyspace a listing names every keyspace's objects under its heading
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"DESCRIBE TABLES","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "Keyspace Mixed\n--------------\n<empty>\n\nKeyspace shop\n-------------\ncustomers  orders\n\nKeyspace system\n---------------\nlocal"
    And the cluster ran no statement

  Scenario: USE switches the session and the listings and names that follow mean that keyspace
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"USE shop;","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to true
    And the reply on "pty:data:connection-aaaa111111" has "output.identifier" equal to "USE"
    And the cluster switched the session to the keyspace "shop"
    And the cluster ran no statement
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"DESCRIBE TABLES","blockID":"blk2"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "customers  orders"
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"describe table orders","blockID":"blk3"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "DDL kind=tables keyspace=shop name=orders"
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"DESCRIBE KEYSPACE","blockID":"blk4"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "DDL kind=keyspace keyspace=shop name="

  Scenario: USE with a quoted name keeps its case
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"USE \"Mixed\" -- the other one","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to true
    And the cluster switched the session to the keyspace "Mixed"

  Scenario: A keyspace that does not exist is answered as the server does and the session is unchanged
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"USE nope","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "Keyspace 'nope' does not exist"
    And the cluster switched no keyspace
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"DESCRIBE TABLE orders","blockID":"blk2"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "No keyspace specified and no current keyspace"

  Scenario Outline: A name that does not exist is answered in the words of cqlsh
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "<error>"
    And the reply on "pty:data:connection-aaaa111111" has "output.allCompleted" equal to true
    And the cluster ran no statement

    Examples:
      | command                          | error                                          |
      | "DESCRIBE KEYSPACE nope"         | 'nope' not found in keyspaces                  |
      | "DESCRIBE TABLE nope.orders"     | 'nope' not found in keyspaces                  |
      | "DESCRIBE TABLE shop.missing"    | 'missing' not found in keyspace 'shop'         |
      | "DESCRIBE TYPE shop.missing"     | 'missing' not found in keyspace 'shop'         |
      | "DESCRIBE shop.missing"          | 'missing' not found in keyspace 'shop'         |
      | "DESCRIBE missing"               | 'missing' not found in keyspaces               |
      | "DESCRIBE KEYSPACE \"no way\""   | 'no way' not found in keyspaces                |
      | "DESCRIBE KEYSPACE"              | No keyspace specified and no current keyspace  |
      | "DESCRIBE TABLE orders"          | No keyspace specified and no current keyspace  |

  Scenario Outline: What the service cannot produce is a fixed text and not a syntax error from the server
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "<error>"
    And the reply on "pty:data:connection-aaaa111111" does not contain "orders"
    And the cluster ran no statement

    Examples:
      | command                                      | error                                                       |
      | "DESCRIBE FULL SCHEMA"                       | DESCRIBE FULL is not available in this build [unsupported]  |
      | "DESCRIBE ONLY KEYSPACE shop"                | DESCRIBE ONLY is not available in this build [unsupported]  |
      | "DESCRIBE TABLE shop.orders WITH INTERNALS"  | DESCRIBE WITH is not available in this build [unsupported]  |
      | "DESCRIBE TRIGGER orders"                    | DESCRIBE TRIGGER is not available in this build [unsupported] |

  Scenario Outline: A command that is not formed as cqlsh takes it is improper and asks nothing
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<command>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.data.message" equal to "<message>"
    And the cluster ran no statement
    And the cluster switched no keyspace

    Examples:
      | command                                   | message                    |
      | "DESCRIBE"                                | Improper DESCRIBE command. |
      | "DESCRIBE TABLE"                          | Improper DESCRIBE command. |
      | "DESCRIBE CLUSTER now"                    | Improper DESCRIBE command. |
      | "DESCRIBE KEYSPACES; SELECT 1"            | Improper DESCRIBE command. |
      | "DESCRIBE TABLE \"open"                   | Improper DESCRIBE command. |
      | "DESCRIBE TABLE aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" | Improper DESCRIBE command. |
      | "USE"                                     | Improper USE command.      |
      | "USE a.b"                                 | Improper USE command.      |
      | "USE shop; DROP KEYSPACE shop"            | Improper USE command.      |

  Scenario Outline: The words inside a statement are CQL, not a command
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":<statement>,"blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.identifier" equal to "<identifier>"
    And the cluster ran only the statement <statement>
    And the cluster switched no keyspace

    Examples:
      | statement                                  | identifier |
      | "SELECT 'DESCRIBE KEYSPACES' FROM ks.t"    | SELECT     |
      | "SELECT * FROM ks.t; -- DESCRIBE CLUSTER"  | SELECT     |
      | "INSERT INTO ks.t (a) VALUES ('USE shop')" | INSERT     |
      | "SELECT * FROM ks.t -- trailing comment"   | SELECT     |
      | "SELECT * FROM ks.t;"                      | SELECT     |
      | "SELECT * FROM ks.t /* c */ ;"             | SELECT     |

  Scenario: A cluster that fails the read is answered with a fixed text that names neither the host nor the credentials
    Given the cluster fails metadata reads with an error mentioning "db-secret.internal refused Zq9!hunter-two for cass-admin-7"
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"DESCRIBE KEYSPACES","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.success" equal to false
    And the reply on "pty:data:connection-aaaa111111" does not contain "db-secret"
    And the reply on "pty:data:connection-aaaa111111" does not contain "Zq9"
    And the reply on "pty:data:connection-aaaa111111" does not contain "cass-admin-7"

  Scenario: A description asked for a connection that is not open is answered as a failure
    When the main window sends "pty:command" with the payload {"id":"connection-bbbb222222","cmd":"DESCRIBE KEYSPACES","blockID":"blk1"}
    Then the reply on "pty:data:connection-bbbb222222" has "output.success" equal to false
