# The page may ask the main process to open exactly two kinds of thing: an
# http or https link, and a preview file that the transform service wrote in
# this run, named by its bare file name. The handler is started with an
# argument list and no shell. Everything else, including folders and paths, is
# refused, and a refusal says nothing about the target.
#
# Isolation: each scenario works in its own temporary workbench folder and a
# recording stand-in for the system handler. Scenarios are parallel-safe.
Feature: Opening links and preview files behind the IPC layer
  As a workbench user
  I want links and media previews to open in my system's apps
  So that no page can make the app start anything else

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services

  Scenario: An https link is opened
    When the main window invokes "shell:open" with the payload {"url":"https://axonops.com/docs?a=1"}
    Then the call succeeds
    And the opener launched the link "https://axonops.com/docs?a=1"

  Scenario Outline: A target that is not a plain web link is refused and nothing is launched
    When the main window invokes "shell:open" with the payload <payload>
    Then the call is refused
    And the refusal does not contain "passwd"
    And the opener has launched 0 targets

    Examples:
      | payload                                        |
      | {"url":"file:///etc/passwd"}                   |
      | {"url":"javascript:alert(1)"}                  |
      | {"url":"https://user:pw@example.com/"}         |
      | {"url":"/etc/passwd"}                          |
      | {"url":"ftp://example.com/x"}                  |
      | {"url":"https://example.com:99999999/"}        |
      | {"preview":"/etc/passwd"}                      |
      | {"preview":"../preview_item_0123456789abcdef.png"} |
      | {"preview":"preview_item_0123456789abcdef.png"} |
      | {"url":"https://a.com","preview":"x"}          |
      | {"path":"/etc/passwd"}                         |

  Scenario: A preview the transform service wrote is opened by its name
    When the main window sends "blob:convert-write" with the payload {"requestID":"req1","itemType":"png","blobHEXString":"0x89504e47","randomID":"r"}
    Then the call succeeds
    And the reply carries a preview name
    When the main window opens the written preview
    Then the call succeeds
    And the opener launched a file in the temp folder

  Scenario: A preview type outside the media list is not written
    When the main window sends "blob:convert-write" with the payload {"requestID":"req2","itemType":"sh","blobHEXString":"00"}
    Then the call succeeds
    And the opener has launched 0 targets

  Scenario: The intro window cannot open anything
    When the intro window invokes "shell:open" with the payload {"url":"https://axonops.com"}
    Then the call is refused for this window
    And the opener has launched 0 targets
