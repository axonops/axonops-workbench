# The work area's left tree and the CQL descriptions of its nodes are read
# through pty:metadata and pty:cql-desc, over the session pty:create opened.
# The main process answers on the reply channels the page listens on, in the
# shape the tree is built from. Whatever goes wrong is an answer with
# success false and a fixed text, so the callback runs and the tree shows its
# empty state; no answer holds a host, a credential or the driver's own text.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: The schema tree and CQL descriptions through the pty channels
  As a workbench user
  I want the connected cluster's keyspaces and tables in the work area
  So that I can browse the schema and read its CQL without leaking credentials

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And the cluster is named "Shop Cluster" and uses the partitioner "org.apache.cassandra.dht.Murmur3Partitioner"
    And the cluster has these keyspaces:
      | name         | virtual |
      | shop         | no      |
      | system_views | yes     |
    And the keyspace "shop" has these tables:
      | name   | virtual |
      | orders | no      |
    And the table "orders" of keyspace "shop" has these columns:
      | name    | type      | kind          | position | clusteringOrder |
      | user_id | uuid      | partition_key | 0        | none            |
      | placed  | timestamp | clustering    | 0        | desc            |
      | total   | decimal   | regular       | -1       | none            |
      | tag     | text      | static        | -1       | none            |
    And the ipc layer serves the cql channels over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = db-secret.internal\nport = 9042\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}

  Scenario: The tree of a connected cluster is answered in the shape the renderer builds it from
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "connectionID" equal to "connection-aaaa111111"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.success" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.cluster_name" equal to "Shop Cluster"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.partitioner" equal to "org.apache.cassandra.dht.Murmur3Partitioner"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.name" equal to "shop"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.1.virtual" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.name" equal to "orders"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.partition_key.0.name" equal to "user_id"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.clustering_key.0.is_reversed" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.primary_key.1.name" equal to "placed"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.columns.0.name" equal to "total"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.columns.1.is_static" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.views" equal to []
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.hosts_info" equal to []
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "db-secret"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "Zq9!hunter-two"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "cass-admin-7"

  Scenario: Views, indexes, types, functions and aggregates are in the tree in the shape the renderer builds it from
    Given the keyspace "shop" has these views:
      | name           | baseTable |
      | orders_by_user | orders    |
    And the table "orders_by_user" of keyspace "shop" has these columns:
      | name    | type      | kind          | position | clusteringOrder |
      | placed  | timestamp | partition_key | 0        | none            |
      | user_id | uuid      | clustering    | 0        | desc            |
      | total   | decimal   | regular       | -1       | none            |
    And the keyspace "shop" has these indexes:
      | name           | table  | kind       |
      | orders_tag_idx | orders | COMPOSITES |
    And the keyspace "shop" has these types:
      | name    | fields            |
      | address | street:text,zip:int |
    And the keyspace "shop" has these functions:
      | name | language | returns | arguments    |
      | plus | java     | int     | a:int,b:int  |
    And the keyspace "shop" has these aggregates:
      | name  | stateFunction | stateType | returns | initialCondition |
      | total | plus          | int       | int     | 0                |
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.success" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.name" equal to "orders"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.views.0.name" equal to "orders_by_user"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.views.0.base_table_name" equal to "orders"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.views.0.partition_key.0.name" equal to "placed"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.views.0.clustering_key.0.is_reversed" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.views.0.columns.0.name" equal to "total"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.views.0.name" equal to "orders_by_user"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.indexes.0.name" equal to "orders_tag_idx"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.indexes.0.kind" equal to "COMPOSITES"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.indexes.0.name" equal to "orders_tag_idx"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.user_types.0.name" equal to "address"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.user_types.0.field_names.1" equal to "zip"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.user_types.0.field_types.1" equal to "int"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.functions.0.name" equal to "plus"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.functions.0.language" equal to "java"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.functions.0.return_type" equal to "int"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.functions.0.argument_names.1" equal to "b"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.functions.0.argument_types.0" equal to "int"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.aggregates.0.name" equal to "total"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.aggregates.0.state_func" equal to "plus"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.aggregates.0.initial_condition" equal to "0"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.1.views" equal to []

  Scenario: Roles and nodes are in the tree, and the nodes have no address
    Given the cluster has these roles:
      | name      | superuser |
      | reader    | no        |
      | cassandra | yes       |
    And the cluster has these nodes:
      | datacenter | rack | count |
      | dc1        | r1   | 2     |
      | dc2        | r1   | 1     |
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.roles.0.role" equal to "cassandra"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.roles.0.is_superuser" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.roles.1.role" equal to "reader"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.roles.1.is_superuser" equal to false
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.hosts_info.0.datacenter" equal to "dc1"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.hosts_info.1.address" equal to "Node 2"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.hosts_info.2.datacenter" equal to "dc2"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.hosts_info.2.address" equal to "Node 1"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.hosts_info.2.is_up" equal to null
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "db-secret"

  Scenario: Roles the user may not read leave an empty list and do not fail the tree
    Given the cluster refuses to read the roles
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.success" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.roles" equal to []
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.name" equal to "orders"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "system_auth"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "Unauthorized"

  Scenario: Objects that cannot be read leave the tables in the tree and leak nothing
    Given the cluster fails object reads with an error mentioning "db-secret.internal 10.9.9.9 Zq9!hunter-two"
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.success" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.tables.0.name" equal to "orders"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.user_types" equal to []
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "db-secret"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "10.9.9.9"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "Zq9!hunter-two"

  Scenario: Objects whose names are not plain identifiers are left out
    Given the keyspace "shop" has these types:
      | name      | fields   |
      | address   | zip:int  |
      | bad name  | zip:int  |
      | x;drop    | zip:int  |
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.user_types.0.name" equal to "address"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has no "result.data.keyspaces.0.user_types.1"

  Scenario: Objects of a keyspace are cut to the cap of a metadata list
    Given the cluster has 10050 user types in the keyspace "shop"
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.truncated" equal to true
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data.keyspaces.0.user_types.9999.name" equal to "t09999"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has no "result.data.keyspaces.0.user_types.10000"

  Scenario: A tree asked for a connection that is not open is answered as a failure
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.success" equal to false
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.data" equal to null
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.error" equal to "no such session [session]"

  Scenario: A cluster that fails the read is answered with a fixed text that names neither the host nor the credentials
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    And the cluster fails metadata reads with an error mentioning "db-secret.internal 10.9.9.9 Zq9!hunter-two cass-admin-7"
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.success" equal to false
    And the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.error" equal to "the request failed [failed]"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "db-secret"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "10.9.9.9"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "Zq9!hunter-two"
    And the reply on "connection:metadata:abc12:connection-aaaa111111" does not contain "cass-admin-7"

  Scenario: A tree asked after the connection was closed is answered as a failure
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    And the main window sends "pty:close" with the payload "connection-aaaa111111"
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.error" equal to "no such session [session]"

  Scenario Outline: A tree request with an invalid payload is refused
    When the main window sends "pty:metadata" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | payload                                                                           |
      | null                                                                              |
      | {}                                                                                |
      | "text"                                                                            |
      | {"id":"connection-aaaa111111"}                                                    |
      | {"metadataSendID":"abc12"}                                                        |
      | {"id":"a:b","metadataSendID":"abc12"}                                             |
      | {"id":"connection-aaaa111111","metadataSendID":"a:b"}                             |
      | {"id":"connection-aaaa111111","metadataSendID":"a*"}                              |
      | {"id":"connection-aaaa111111","metadataSendID":7}                                 |

  Scenario: A tree request with an unexpected field is answered as invalid and does not reach the cluster
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12","keyspace":"shop"}
    Then the reply on "connection:metadata:abc12:connection-aaaa111111" has "result.error" equal to "the connection settings are not valid [invalid]"

  Scenario: The intro window cannot read a schema or a description
    When the intro window sends "pty:metadata" with the payload {"id":"connection-aaaa111111","metadataSendID":"abc12"}
    Then the call is refused for this window
    When the intro window sends "pty:cql-desc" with the payload {"id":"connection-aaaa111111","cqlDescSendID":"d1","scope":{"cluster":true}}
    Then the call is refused for this window

  Scenario Outline: A description is answered with the DDL of the node that was asked for
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:cql-desc" with the payload {"id":"connection-aaaa111111","cqlDescSendID":"d1","scope":<scope>}
    Then the reply on "connection:cql-desc:d1:connection-aaaa111111" has "result.success" equal to true
    And the reply on "connection:cql-desc:d1:connection-aaaa111111" has "result.data.ddl" equal to "<ddl>"
    And the reply on "connection:cql-desc:d1:connection-aaaa111111" has "connectionID" equal to "connection-aaaa111111"

    Examples:
      | scope                                          | ddl                                              |
      | {"cluster":true}                               | DDL kind=cluster keyspace= name=                 |
      | {"keyspace":"shop"}                            | DDL kind=keyspace keyspace=shop name=            |
      | {"keyspace":"shop","table":"orders"}           | DDL kind=tables keyspace=shop name=orders        |
      | {"keyspace":"shop","table":"shop","index":"i1"} | DDL kind=indexes keyspace=shop name=i1          |
      | {"keyspace":"shop","view":"v1"}                | DDL kind=views keyspace=shop name=v1             |

  Scenario Outline: A description that cannot be asked for is answered as invalid
    Given the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}
    When the main window sends "pty:cql-desc" with the payload {"id":"connection-aaaa111111","cqlDescSendID":"d1","scope":<scope>}
    Then the reply on "connection:cql-desc:d1:connection-aaaa111111" has "result.success" equal to false
    And the reply on "connection:cql-desc:d1:connection-aaaa111111" has "result.error" equal to "the connection settings are not valid [invalid]"

    Examples:
      | scope                                                    |
      | {"keyspace":"shop","table":"orders","column":"total"}    |
      | {"table":"orders"}                                       |
      | {}                                                       |
      | {"cluster":true,"keyspace":"shop"}                       |
      | {"keyspace":"shop","type":"a","view":"b"}                |
      | {"keyspace":"bad name"}                                  |
      | {"keyspace":"shop;drop","table":"orders"}                |
      | {"keyspace":"shop","unknown":"x"}                        |

  Scenario: A description for a connection that is not open is answered as a failure
    When the main window sends "pty:cql-desc" with the payload {"id":"connection-aaaa111111","cqlDescSendID":"d1","scope":{"cluster":true}}
    Then the reply on "connection:cql-desc:d1:connection-aaaa111111" has "result.success" equal to false
    And the reply on "connection:cql-desc:d1:connection-aaaa111111" has "result.error" equal to "no such session [session]"

  Scenario Outline: A description request with an invalid payload is refused
    When the main window sends "pty:cql-desc" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | payload                                                                                  |
      | null                                                                                     |
      | {}                                                                                       |
      | {"id":"connection-aaaa111111","scope":{"cluster":true}}                                  |
      | {"id":"a:b","cqlDescSendID":"d1","scope":{"cluster":true}}                               |
      | {"id":"connection-aaaa111111","cqlDescSendID":"d:1","scope":{"cluster":true}}            |
      | {"id":"connection-aaaa111111","cqlDescSendID":"d1","scope":"{\"cluster\":true}"}         |
