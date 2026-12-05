# The page can ask the app to quit or restart, keep its window out of captures,
# show a count on the dock icon and, from the intro window, show one native
# message box. Ending the app is always done the same way: the main window is
# told ("app-terminating") so it can close its work areas, given a short
# grace, and then the app ends. The close button, Quit and Restart share that
# path, and only the first of them acts.
#
# Isolation: each scenario builds its own registry over a recording host that
# stands in for the windows. Scenarios are parallel-safe.
Feature: Window control behind the IPC layer
  As a workbench user
  I want quit, restart and the window's close button to end the app tidily
  So that work areas are closed before the process goes and no page can do more than ask

  Background:
    Given the ipc layer over a recording window host

  Scenario: Quit tells the page, waits a moment and then ends the app
    When the main window sends "options:actions:quit"
    Then the call succeeds
    And the main window was sent "app-terminating"
    And the app ends within 3 seconds without a restart

  Scenario: Restart ends the app and starts a new instance first
    When the main window sends "options:actions:restart"
    Then the call succeeds
    And the app ends within 3 seconds after starting a new instance

  Scenario: Asking twice ends the app once
    When the main window sends "options:actions:quit"
    And the main window sends "options:actions:restart"
    Then the app ends within 3 seconds without a restart
    And the app was ended exactly once

  Scenario Outline: Only the main window can end or restart the app
    When the intro window sends "<channel>"
    Then the call is refused for this window
    And the host was told nothing

    Examples:
      | channel                 |
      | options:actions:quit    |
      | options:actions:restart |

  Scenario: Quit and restart take no payload
    When the main window sends "options:actions:quit" with the payload {"force":true}
    Then the call is refused as an invalid payload
    And the host was told nothing

  Scenario: The close button is held back once so the page can tidy up
    When the close button of the main window is pressed
    Then the close is cancelled
    And the main window was sent "app-terminating"
    And the app ends within 3 seconds without a restart
    When the close button of the main window is pressed
    Then the close is allowed

  Scenario: Closing the intro window is not held back
    When the close button of the intro window is pressed
    Then the close is allowed
    And the host was told nothing

  Scenario Outline: Content protection takes a boolean for the main window
    When the main window sends "content-protection" with the payload <payload>
    Then the call succeeds
    And the window content protection is set to <state>

    Examples:
      | payload | state |
      | true    | on    |
      | false   | off   |

  Scenario Outline: Content protection refuses anything but a boolean
    When the main window sends "content-protection" with the payload <payload>
    Then the call is refused as an invalid payload
    And the host was told nothing

    Examples:
      | payload        |
      | "true"         |
      | 1              |
      | {"enabled":true} |
      | null           |

  Scenario: The intro window cannot change content protection
    When the intro window sends "content-protection" with the payload true
    Then the call is refused for this window

  Scenario Outline: The badge takes a count from 0 to 9999
    When the main window sends "badge:update" with the payload <count>
    Then the call succeeds
    And the badge count is <count>

    Examples:
      | count |
      | 0     |
      | 7     |
      | 9999  |

  Scenario Outline: A badge that is not a count in range is refused
    When the main window sends "badge:update" with the payload <payload>
    Then the call is refused as an invalid payload
    And the host was told nothing

    Examples:
      | payload  |
      | -1       |
      | 10000    |
      | 2.5      |
      | "3"      |
      | {"n":3}  |

  Scenario: The intro window's start-up error is shown as a message box and answered on its channel
    When the intro window sends "box:create" with the payload {"id":"initErrorBoxID","message":"An initialization error requires a retry.","type":"error","buttons":["Exit"],"title":"Initialization Failed","isInitError":true}
    Then the call succeeds
    And the intro window was hidden
    And a "error" message box with the buttons "Exit" is shown over the intro window
    When the person picks button 0 in the message box
    Then the intro window was sent "box:initErrorBoxID" with the response 0

  Scenario: Only one message box is open at a time
    Given the intro window has opened a message box
    When the intro window sends "box:create" with the payload {"id":"second","message":"m","buttons":["OK"]}
    Then the call is refused
    And 1 message box was shown

  Scenario: The main window cannot show message boxes
    When the main window sends "box:create" with the payload {"id":"x","message":"m","buttons":["OK"]}
    Then the call is refused for this window
    And the host was told nothing

  Scenario Outline: A message box request that asks for more than text and buttons is refused
    When the intro window sends "box:create" with the payload <payload>
    Then the call is refused as an invalid payload
    And the host was told nothing

    Examples:
      | payload                                                                |
      | {"id":"x","message":"m","buttons":[]}                                  |
      | {"id":"a:b","message":"m","buttons":["OK"]}                            |
      | {"id":"create","message":"m","buttons":["OK"]}                         |
      | {"id":"x","message":"m","type":"showOpenDialog","buttons":["OK"]}      |
      | {"id":"x","message":"m","buttons":["a","b","c","d","e"]}               |
      | {"id":"x","message":"m","buttons":["OK"],"defaultId":0}                |
      | {"id":"x","message":"m","buttons":["OK"],"checkboxLabel":"remember"}   |
      | {"id":"x","message":"bell\u0007","buttons":["OK"]}                     |
