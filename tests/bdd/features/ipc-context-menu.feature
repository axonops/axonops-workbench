# The renderer's right-click menus are built in the main process from data. An
# item names one of an allowlist of events and carries the strings of its
# payload; picking it pushes that event to the window that asked. No string of
# code is evaluated, and a menu with anything the allowlist does not know is
# refused whole.
#
# Isolation: each scenario builds its own registry over a recording host.
# Scenarios are parallel-safe.
Feature: Context menus built from data
  As a workbench user
  I want the right-click menus of the schema tree to work
  So that I can act on a keyspace or table without the page being able to run code in the main process

  Background:
    Given the ipc layer with a context menu host

  Scenario: A menu is shown where the page asked and a pick pushes its event back
    When the main window sends "show-context-menu" with the payload {"items":[{"label":"Drop table","event":"drop-table","payload":{"btnID":"_b1","keyspaceName":"shop","tabID":"_t1","tableName":"orders","textareaID":"_x1"}}],"x":120,"y":80}
    Then the call succeeds
    And the host shows a menu in the "main" window at 120,80 with 1 item
    And nothing is pushed to the window
    When the person picks the menu item "Drop table"
    Then the "main" window is pushed "drop-table" with "keyspaceName" equal to "shop"
    And the "main" window is pushed "drop-table" with "btnID" equal to "_b1"

  Scenario: A submenu item carries the boolean of its payload
    When the main window sends "show-context-menu" with the payload {"items":[{"label":"Get CQL description","submenu":[{"label":"Save it as a text file","event":"cql-desc:get","payload":{"connectionID":"c1","scope":"{\"keyspace\":\"shop\"}","tabID":"_t","nodeID":"n1","saveAsFile":true}}]}],"x":1,"y":2}
    Then the call succeeds
    When the person picks the menu item "Save it as a text file"
    Then the "main" window is pushed "cql-desc:get" with "saveAsFile" equal to true
    And the "main" window is pushed "cql-desc:get" with "scope" equal to "{\"keyspace\":\"shop\"}"

  Scenario: Separators, hidden items and headings
    When the main window sends "show-context-menu" with the payload {"items":[{"label":"features","enabled":false},{"type":"separator"},{"label":"hidden","event":"workarea:close","payload":{"btnID":"b"},"visible":false},{"label":"Close connection","event":"workarea:close","payload":{"btnID":"b"}}],"x":1,"y":2}
    Then the host shows a menu in the "main" window at 1,2 with 3 items
    When the person picks the menu item "features"
    Then nothing is pushed to the window

  Scenario Outline: A menu that names something the allowlist does not know is refused whole
    When the main window sends "show-context-menu" with the payload {"items":[{"label":"Fine","event":"workarea:close","payload":{"btnID":"b"}},{"label":"Bad","event":"<event>","payload":<payload>}],"x":1,"y":2}
    Then the call is refused as an invalid payload
    And the host shows no menu
    And the refusal does not repeat the payload

    Examples:
      | event                     | payload                       |
      | quit-everything           | {}                            |
      | pty:create                | {}                            |
      | () => process.exit()      | {}                            |
      | workarea:close            | {"btnID":"b","extra":"x"}     |
      | workarea:close            | {"btnID":7}                   |
      | cql-desc:get              | {"saveAsFile":"true"}         |

  Scenario Outline: A malformed menu is refused
    When the main window sends "show-context-menu" with the payload <payload>
    Then the call is refused as an invalid payload
    And the host shows no menu

    Examples:
      | payload                                                                                     |
      | {"items":[],"x":1,"y":2}                                                                    |
      | {"items":[{"label":"x","click":"() => 1"}],"x":1,"y":2}                                     |
      | {"items":[{"label":"x\\ny"}],"x":1,"y":2}                                                    |
      | {"items":[{"event":"workarea:close","payload":{"btnID":"b"}}],"x":1,"y":2}                  |
      | {"items":[{"label":"x","submenu":[{"label":"y","submenu":[{"label":"z","submenu":[{"label":"u","submenu":[{"label":"v","submenu":[{"label":"w"}]}]}]}]}]}],"x":1,"y":2} |
      | {"items":[{"label":"x"}],"x":-1,"y":2}                                                      |

  Scenario: A text field gets the reduced editing menu, run by the shell
    When the main window sends "show-context-menu" with the payload {"items":[{"label":"Cut","role":"cut"},{"label":"Copy","role":"copy"},{"label":"Paste","role":"paste"},{"label":"Select All","role":"selectAll"}],"x":10,"y":20}
    Then the host shows a menu in the "main" window at 10,20 with 4 items
    And the menu has the editing items "cut,copy,paste,selectAll"
    When the person picks the menu item "Paste"
    Then nothing is pushed to the window

  Scenario Outline: An editing item that is not on the short list, or that carries more, is refused
    When the main window sends "show-context-menu" with the payload {"items":[{"label":"Edit",<item>}],"x":1,"y":2}
    Then the call is refused as an invalid payload
    And the host shows no menu

    Examples:
      | item                                                          |
      | "role":"quit"                                                 |
      | "role":"delete"                                               |
      | "role":"copy","event":"workarea:close","payload":{"btnID":"b"} |
      | "role":"copy","submenu":[{"label":"x"}]                       |

  Scenario: Only the main window may ask for a menu
    When the intro window sends "show-context-menu" with the payload {"items":[{"label":"x"}],"x":1,"y":2}
    Then the call is refused for this window
    And the host shows no menu
