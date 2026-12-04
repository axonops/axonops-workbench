# The page can end the tunnel creation of a connection test or session it
# started, and tell the main process that the ID it knows a tunnel's owner by
# has changed. A tunnel is named after the window and the page's ID, so a
# window reaches only its own, and the answer never says whether a tunnel was
# there.
#
# Isolation: each scenario builds its own registry over a recording stand-in
# for the tunnel manager. Scenarios are parallel-safe.
Feature: Ending and renaming SSH tunnels behind the IPC layer
  As a workbench user
  I want to stop a connection test and have its tunnel stopped with it
  So that no tunnel is left open by something I cancelled

  Background:
    Given the ipc layer over a recording tunnel manager

  Scenario: Terminating answers as the Electron app did and ends the window's own tunnel
    When the main window sends "ssh-tunnel:terminate" with the payload "req-77"
    Then the call succeeds
    And the reply "ssh-tunnel:create:result:req-77" is {"object":null,"port":0,"error":"Creation process has been terminated","terminated":true,"requestID":"req-77"}
    And the tunnel manager was asked to end "main/req-77"

  Scenario: An ID that names nothing is answered the same way
    Given the ipc layer with no tunnel manager
    When the main window sends "ssh-tunnel:terminate" with the payload "nothing-here"
    Then the call succeeds
    And the reply "ssh-tunnel:create:result:nothing-here" is {"object":null,"port":0,"error":"Creation process has been terminated","terminated":true,"requestID":"nothing-here"}

  Scenario: Renaming the owner of a tunnel is done within the window
    When the main window sends "ssh-tunnel:update" with the payload {"oldID":"temp-1","newID":"final-2"}
    Then the call succeeds
    And the tunnel manager was asked to rename "main/temp-1" to "main/final-2"

  Scenario Outline: A payload that is not an ID of the right shape is refused and nothing is done
    When the main window sends "<channel>" with the payload <payload>
    Then the call is refused as an invalid payload
    And the tunnel manager was asked nothing

    Examples:
      | channel              | payload                                  |
      | ssh-tunnel:terminate | ""                                       |
      | ssh-tunnel:terminate | "a:b"                                    |
      | ssh-tunnel:terminate | "../other"                               |
      | ssh-tunnel:terminate | {"id":"x"}                               |
      | ssh-tunnel:update    | {"oldID":"a"}                            |
      | ssh-tunnel:update    | {"oldID":"a","newID":"b/c"}              |
      | ssh-tunnel:update    | {"oldID":"a","newID":"b","window":"x"}   |

  Scenario Outline: Only the main window can end or rename tunnels
    When the intro window sends "<channel>" with the payload <payload>
    Then the call is refused for this window
    And the tunnel manager was asked nothing

    Examples:
      | channel              | payload                        |
      | ssh-tunnel:terminate | "req-1"                        |
      | ssh-tunnel:update    | {"oldID":"a","newID":"b"}      |
