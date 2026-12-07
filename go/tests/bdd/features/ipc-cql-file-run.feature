# A file of statements (SOURCE) and COPY outlive a call, so each runs as a job of
# the session: pty:command answers at once and the job pushes what it has on the
# channels the page already listens on. The file is only ever a grant of a
# dialog, written as 'grant:<token>'; a path is refused with a fixed text that
# does not repeat it. The stop button ends the job between statements.
#
# Isolation: each scenario works in its own temporary workbench folder, with
# its own fake cluster, removed in the After hook. Scenarios are parallel-safe.
Feature: File runs and COPY behind the pty channels
  As a workbench user
  I want to run a file of statements and copy a table to or from a file
  So that I can load and unload data from the query editor

  Background:
    Given an empty workbench folder
    And a cluster that accepts connections
    And a COPY cluster with the table "shop.items" with the columns:
      | name | type | kind          |
      | id   | uuid | partition_key |
      | name | text | regular       |
    And the table holds the rows:
      | id                                   | name           |
      | 11111111-2222-3333-4444-555555555555 | plain          |
      | 22222222-2222-3333-4444-555555555555 | with,comma     |
    And the ipc layer serves COPY and file runs over that cluster
    And a workspace "Main" exists with the ID "workspace-abc1234567"
    And the main window invokes "connections:save" with the payload {"workspaceId":"workspace-abc1234567","connection":{"name":"Production","cqlshrc":"[connection]\nhostname = 10.0.0.5\n","info":{"id":"connection-aaaa111111","datacenter":"dc1","secrets":{"username":"cass-admin-7","password":"Zq9!hunter-two"}}}}
    And the main window sends "pty:create" with the payload {"id":"connection-aaaa111111","workspaceID":"workspace-abc1234567"}

  Scenario: A file of statements runs one by one and reports as it goes
    Given the user picks the file "run.cql" holding:
      """
      -- three statements
      CONSISTENCY QUORUM
      CREATE TABLE IF NOT EXISTS shop.extra (id int PRIMARY KEY, note text);
      INSERT INTO shop.extra (id, note) VALUES (1, 'semi;colon');
      """
    When the main window runs the chosen file with stopOnError true
    Then the call has no replies
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.isComplete" equal to true
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsTotal" equal to 3
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsRun" equal to 3
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsFailed" equal to 0
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.success" equal to true
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "blockID" equal to "blk1"
    And the cluster ran the statement "INSERT INTO shop.extra (id, note) VALUES (1, 'semi;colon')"
    And every push went to the window "main"
    And no push mentions "run.cql"

  Scenario: A failed statement is listed once, escaped, and the run goes on
    Given the statement "BAD <b>x</b>" is refused with code 2000 and the message "no viable <b>alternative</b>"
    And the user picks the file "run.cql" holding:
      """
      SELECT 1;
      BAD <b>x</b>;
      SELECT 3;
      """
    When the main window runs the chosen file with stopOnError false
    Then within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.isComplete" equal to true
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsRun" equal to 3
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsFailed" equal to 1
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.success" equal to false
    And the file run reported an error containing "Line 2: [2000]: no viable &lt;b&gt;alternative&lt;/b&gt;"
    And the file run reported no error containing "<b>"

  Scenario: The first failure ends the run when the page says so
    Given the statement "FAIL" is refused with code 2000 and the message "no"
    And the user picks the file "run.cql" holding:
      """
      SELECT 1;
      FAIL;
      SELECT 3;
      """
    When the main window runs the chosen file with stopOnError true
    Then within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsRun" equal to 2
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.isComplete" equal to true
    And the cluster saw no statement mentioning "SELECT 3"

  Scenario: What is left without a closing semicolon is a failed statement
    Given the user picks the file "run.cql" holding:
      """
      SELECT 1;
      SELECT 'never closed
      """
    When the main window runs the chosen file with stopOnError false
    Then within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsFailed" equal to 1
    And the file run reported an error containing "Line 2: the statement is not complete"

  Scenario: A COPY inside a file is refused and its grant is not echoed
    Given the user picks the file "run.cql" holding:
      """
      COPY shop.items TO '/home/someone/secret.csv';
      SELECT 1;
      """
    When the main window runs the chosen file with stopOnError false
    Then within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.statementsFailed" equal to 1
    And the file run reported an error containing "COPY is not available in this build"
    And no push mentions "someone"
    And no push mentions "secret.csv"

  Scenario: The stop button ends a run between statements
    Given the statement "SELECT * FROM slow" never finishes until released
    And the user picks the file "run.cql" holding:
      """
      SELECT 1;
      SELECT * FROM slow;
      SELECT 3;
      """
    And the main window runs the chosen file with stopOnError false
    And the cluster is working on a blocked statement
    When the main window sends "pty:stop-source-execution" with the payload "connection-aaaa111111"
    Then the reply on "pty:stop-source-execution:connection-aaaa111111" has "output.success" equal to true
    And the reply on "pty:stop-source-execution:connection-aaaa111111" has "output.cancelled" equal to true
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.cancelled" equal to true
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.isComplete" equal to true
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.success" equal to false
    And the cluster saw no statement mentioning "SELECT 3"

  Scenario Outline: Anything but a grant is refused with a fixed text that does not repeat it
    When the main window runs the file command "<command>"
    Then within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.isComplete" equal to true
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.errors.0" equal to "a file is chosen with the Execute file button, select it again"
    And no push mentions "someone"

    Examples:
      | command                           |
      | /home/someone/private/seed.cql    |
      | ../../etc/passwd                  |
      | grant:short                       |
      | grant:not-hex-not-hex-not-hex-not-hex-not-hex-not-hex-not-hex-not-hex- |

  Scenario: A grant runs once
    Given the user picks the file "run.cql" holding:
      """
      SELECT 1;
      """
    And the main window runs the chosen file with stopOnError false
    And within 5 seconds the last push on "cql:file:execute:data:connection-aaaa111111" has "output.isComplete" equal to true
    When the main window runs the chosen file with stopOnError false
    Then within 5 seconds a push on "cql:file:execute:data:connection-aaaa111111" has "output.errors.0" containing "can no longer be used"

  Scenario: A table is copied to a file the user chose
    Given the user picks the new file "out.csv" to save to
    When the main window runs the COPY "COPY shop.items TO FILE WITH HEADER = true"
    Then the call has no replies
    And within 5 seconds a push on "pty:data:connection-aaaa111111" has "output.data.message" containing "2 rows exported to 1 files"
    And the outside file "out.csv" holds exactly:
      """
      id,name
      11111111-2222-3333-4444-555555555555,plain
      22222222-2222-3333-4444-555555555555,"with,comma"
      """
    And within 5 seconds the last push on "pty:data:connection-aaaa111111" has "output.allCompleted" equal to true
    And within 5 seconds the last push on "pty:data:connection-aaaa111111" has "output.identifier" equal to "COPY"
    And every push went to the window "main"
    And no push mentions "out.csv"

  Scenario: A file the user chose is copied into the table, with progress lines
    Given the user picks the file "in.csv" holding:
      """
      33333333-2222-3333-4444-555555555555,third
      44444444-2222-3333-4444-555555555555,"fourth, with comma"
      """
    When the main window runs the COPY "COPY shop.items FROM FILE WITH MAXBATCHSIZE = 1"
    Then within 5 seconds a push on "pty:data:connection-aaaa111111" has "output.data.message" containing "Processed: 2 rows"
    And within 5 seconds a push on "pty:data:connection-aaaa111111" has "output.data.message" containing "2 rows imported from 1 files"
    And the cluster ran a statement holding:
      """
      VALUES (44444444-2222-3333-4444-555555555555, 'fourth, with comma')
      """

  Scenario: A COPY that names a path is answered at once with a fixed text
    When the main window sends "pty:command" with the payload {"id":"connection-aaaa111111","cmd":"COPY shop.items TO '/home/someone/secret.csv'","blockID":"blk1"}
    Then the reply on "pty:data:connection-aaaa111111" has "output.allCompleted" equal to true
    And the reply on "pty:data:connection-aaaa111111" has "output.error" equal to "COPY cannot name a file here: use Copy To/From in the table's menu to choose it"
    And the reply on "pty:data:connection-aaaa111111" does not contain "someone"
    And the cluster ran no statement
