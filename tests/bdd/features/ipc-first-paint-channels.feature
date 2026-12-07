# The channels on the path to the first paint of the main window, over the real
# config, logging and transform services (the transform service with an
# in-memory key store). The application's own wiring is covered by the Xvfb
# probe; these scenarios check the payload shapes the renderer sends and the
# answers it listens for.
#
# Isolation: each scenario works in its own temporary workbench folder, removed
# in the After hook. Scenarios are parallel-safe.
Feature: Channels of the first-paint path
  As a workbench user
  I want the start-up of the app to behave as it did before the move
  So that the intro, the licence notice and the logs work unchanged

  Background:
    Given an empty workbench folder

  Scenario: The intro window learns the notice was acknowledged
    Given a config file with the licence notice acknowledged
    And the ipc layer over the real services
    When the intro window sends "cassandra-copyright-acknowledged"
    Then the caller receives the reply "cassandra-copyright-acknowledged" with the value true

  Scenario: A first run asks for the acknowledgement and remembers it
    Given a config file with the licence notice not acknowledged
    And the ipc layer over the real services
    When the intro window sends "cassandra-copyright-acknowledged"
    Then the caller receives the reply "cassandra-copyright-acknowledged" with the value false
    When the intro window sends "cassandra-copyright-acknowledged:true"
    And the intro window sends "cassandra-copyright-acknowledged"
    Then the caller receives the reply "cassandra-copyright-acknowledged" with the value true

  Scenario: The main window cannot read the notice channel meant for the intro
    Given a config file with the licence notice acknowledged
    And the ipc layer over the real services
    When the main window sends "cassandra-copyright-acknowledged"
    Then the call is refused for this window

  Scenario: The renderer starts a session log and the folder stays hidden
    Given the ipc layer over the real services
    When the main window sends "logging:init" with the payload {"date":1700000000000,"id":"abc12"}
    And the main window sends "logging:add" with the payload {"date":1700000000001,"type":"info","log":"renderer line"}
    And the main window invokes "logging:get:info" with the payload null
    Then the returned value has a null folder and a file name ending in "-abc12.log"
    And the session log contains "renderer line"

  Scenario: A second session start is refused
    Given the ipc layer over the real services
    When the main window sends "logging:init" with the payload {"id":"abc12"}
    And the main window sends "logging:init" with the payload {"id":"def34"}
    Then the call is refused

  Scenario: A metadata blob is saved encrypted and read back
    Given the ipc layer over the real services
    When the main window sends "background:text:encrypt" with the payload {"text":"snippet text","keychainOSName":"metadata_ab12"}
    And the main window sends "background:text:decrypt" with the payload {"requestID":"_42","keychainOSName":"metadata_ab12"}
    Then the caller receives the reply "background:text:decrypt:result:_42" with the text "snippet text"
    And the metadata blob "metadata_ab12" on disk does not contain "snippet text"

  Scenario: A blob that was never saved reads as an empty text
    Given the ipc layer over the real services
    When the main window sends "background:text:decrypt" with the payload {"requestID":"_43","keychainOSName":"metadata_none"}
    Then the caller receives the reply "background:text:decrypt:result:_43" with the text ""

  Scenario Outline: The renderer cannot hand the layer a key or a request ID that is not one
    Given the ipc layer over the real services
    When the main window sends "<channel>" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | channel                 | payload                                                              |
      | background:text:encrypt | {"key":"-----BEGIN PUBLIC KEY-----","text":"x","keychainOSName":"n"} |
      | background:text:decrypt | {"requestID":"a:b","keychainOSName":"n"}                             |

  Scenario: A name that is not a plain metadata name is refused and nothing is written
    Given the ipc layer over the real services
    When the main window sends "background:text:encrypt" with the payload {"text":"x","keychainOSName":"../../escape"}
    Then the call is refused
    And no metadata blob exists outside the internal data folder
