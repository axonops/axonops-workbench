# Two jobs Electron ran in its hidden background window are answered by the
# main process: telling which lines of a text changed, and turning a picked file
# into the hex text of a blob field. A file is never named by a path: the page
# passes the grant a file dialog gave it, which is used up by the read.
#
# Isolation: each scenario works in its own temporary workbench folder and a
# folder of picked files outside it, both removed in the After hook.
# Scenarios are parallel-safe.
Feature: Text differences and blob files behind the IPC layer
  As a workbench user
  I want changed lines to be found and a picked file to fill a blob field
  So that the page never reads a file or does the heavy work itself

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services

  Scenario: Changed and added lines are answered on the request's channel
    When the main window sends "detect-differentiation" with the payload {"requestID":"req1","oldText":"a b\nc","newText":"a  x\nc\nnew line "}
    Then the call succeeds
    And the reply "detect-differentiation:result:req1" is {"result":[{"number":0,"content":"ab","type":"CHANGE"},{"number":2,"content":"new line","type":"ADD"}],"requestID":"req1"}

  Scenario: Texts over the cap answer an empty result so the page's callback still runs
    When the main window sends "detect-differentiation" with a request carrying texts of 3 MiB
    Then the call succeeds
    And the reply "detect-differentiation:result:req1" is {"result":[],"requestID":"req1"}

  Scenario Outline: A request that cannot name its answer channel is refused
    When the main window sends "detect-differentiation" with the payload <payload>
    Then the call is refused as an invalid payload

    Examples:
      | payload                                          |
      | {"requestID":"a:b","oldText":"","newText":""}    |
      | {"requestID":"","oldText":"","newText":""}       |
      | {"requestID":"r","oldText":"","newText":"","x":1} |
      | {"requestID":"r","oldText":5,"newText":""}       |

  Scenario: The intro window cannot ask for differences
    When the intro window sends "detect-differentiation" with the payload {"requestID":"r","oldText":"","newText":""}
    Then the call is refused for this window

  Scenario: A picked file becomes the hex text of a blob
    Given a picked file "item.bin" holding "AB"
    When the main window picks the file "item.bin"
    And the main window reads the picked file as a blob
    Then the call succeeds
    And the reply "blob:read-convert:result:blob1" is {"itemHEXString":"0x4142","requestID":"blob1"}
    And the answer does not hold the picked folder

  Scenario: A file over the page's limit is reported as too large and no hex is sent
    Given a picked file "item.bin" holding "ABCD"
    When the main window picks the file "item.bin"
    And the main window reads the picked file as a blob limited to 3 bytes
    Then the call succeeds
    And the reply "blob:read-convert:result:blob1" is {"itemHEXString":"","requestID":"blob1","tooLarge":true}

  Scenario: A grant is used up by the first read
    Given a picked file "item.bin" holding "AB"
    When the main window picks the file "item.bin"
    And the main window reads the picked file as a blob
    And the main window reads the picked file as a blob
    Then the call succeeds
    And the reply "blob:read-convert:result:blob1" is {"itemHEXString":"","requestID":"blob1"}

  Scenario Outline: A path or a malformed request is refused and the file is not read
    When the main window sends "blob:read-convert" with the payload <payload>
    Then the call is refused as an invalid payload
    And the refusal does not contain "passwd"

    Examples:
      | payload                                        |
      | {"requestID":"r","itemPath":"/etc/passwd"}     |
      | {"requestID":"r","grant":"/etc/passwd"}        |
      | {"requestID":"r"}                              |
      | {"requestID":"a:b","grant":"00ff"}             |
      | {"requestID":"r","grant":"00ff","maxBytes":-1} |

  Scenario: The intro window cannot read files into blobs
    When the intro window sends "blob:read-convert" with the payload {"requestID":"r","grant":"00ff"}
    Then the call is refused for this window
