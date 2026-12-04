# The Go side of the tunnel manager can name the tunnels it opens after its
# own IDs, so that a creation still under way can be ended, a tunnel can be
# renamed and an end that arrives before the creation is not lost. The names
# are not part of what the web view can call: it has no method that takes one.
#
# Waits: the silent server accepts the connection and never answers, so a
# pending open is observed by waiting (bounded to 5 seconds) for the server to
# have accepted it.
# Isolation: servers live on 127.0.0.1 and are stopped by the After hook.
# Scenarios are parallel-safe except those tagged @serial, which compare the
# process-wide goroutine count and run one at a time.
Feature: Labelled SSH tunnels
  As the workbench's main process
  I want to end or rename a tunnel by the name its owner gave it
  So that a test or a session that is cut short leaves no tunnel behind

  Background:
    Given an empty workbench folder
    And a destination service that echoes what it receives
    And an SSH server in front of the destination
    And the SSH server accepts the password "correct horse"
    And I sign in with the password "correct horse"

  @serial
  Scenario: An open tunnel is ended by its label and releases everything
    Given I open the tunnel under the label "main/proc1"
    When I terminate the label "main/proc1"
    Then the tunnel's local port no longer accepts connections
    And asking for the status of any of the tunnels fails with an unknown tunnel error
    And every goroutine started for the tunnels has ended

  Scenario: A creation still under way is aborted
    Given a server that accepts connections but never speaks SSH
    And I start opening a labelled tunnel to the silent server under the label "main/req1"
    When I terminate the label "main/req1"
    Then the pending open fails with a terminated error
    And a tunnel can then be opened through the working SSH server

  Scenario: An end that arrives before the creation is remembered and used up
    When I terminate the label "main/early"
    Then opening a tunnel under the label "main/early" fails with a terminated error
    And a tunnel can then be opened under the label "main/early"

  Scenario: A label that is in use cannot be given to a second tunnel
    Given I open the tunnel under the label "main/one"
    Then opening a tunnel under the label "main/one" fails with an invalid request error
    And data sent through the tunnel's local port comes back from the destination

  Scenario: Renaming moves the label and leaves the tunnel running
    Given I open the tunnel under the label "main/temp"
    When I rename the label "main/temp" to "main/final"
    Then the rename is accepted
    When I ask for the status of the tunnel
    Then the tunnel is reported as "open" on its local port
    When I terminate the label "main/final"
    Then the tunnel's local port no longer accepts connections

  Scenario: The old label no longer reaches a renamed tunnel
    Given I open the tunnel under the label "main/temp"
    And I rename the label "main/temp" to "main/final"
    When I terminate the label "main/temp"
    And I ask for the status of the tunnel
    Then the tunnel is reported as "open" on its local port

  Scenario Outline: A rename that cannot be done changes nothing
    Given I open the tunnel under the label "main/a"
    And I open the tunnel under the label "main/b"
    When I rename the label "<from>" to "<to>"
    Then the rename is refused
    When I ask for the status of the tunnel
    Then the tunnel is reported as "open" on its local port

    Examples:
      | from     | to       |
      | main/a   | main/b   |
      | main/zzz | main/c   |
      | main/a   | main/a   |
      | main/a   |          |

  Scenario: Labels that are not plain text are refused and no tunnel is made
    When I try to open a tunnel under a label with a line break
    Then the open fails with an invalid request error
    And no tunnel was created

  Scenario: The web view's calls carry no label
    Then the web view's tunnel request has no label field
    And the web view's tunnel service has no method that takes a label
