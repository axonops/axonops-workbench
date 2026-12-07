# Starting the app while it is already running opens no second app: the new
# process exits and the running one brings its window forward. A minimised main
# window is restored and focused; one that is shown is focused; during
# start-up, while the main window is still hidden, the intro window is focused
# and the main window stays hidden. Nothing the second launch carries is used.
Feature: Second launch of the application
  As a workbench user
  I want a second start of the app to bring up the window I already have
  So that I never wonder where the running app went

  Scenario: A minimised main window is restored and focused
    Given the main window is minimised
    When the app is started again
    Then the second launch brought the "main-restored" forward
    And the main window was restored then focused

  Scenario: A shown main window is focused and keeps its state
    Given the main window is shown
    When the app is started again
    Then the second launch brought the "main-focused" forward
    And the main window was focused

  Scenario: During start-up the intro window is focused and the main window stays hidden
    Given the main window is hidden
    And the intro window is shown
    When the app is started again
    Then the second launch brought the "intro-focused" forward
    And the intro window was focused
    And the main window was nothing

  Scenario: A main window that is shown wins over a lingering intro window
    Given the main window is shown
    And the intro window is shown
    When the app is started again
    Then the main window was focused
    And the intro window was nothing

  Scenario: With no window on screen a second launch does nothing
    Given the main window is hidden
    And the intro window is hidden
    When the app is started again
    Then the second launch brought the "nothing" forward
    And the main window was nothing
    And the intro window was nothing

  Scenario: Several launches in a row restore the window once
    Given the main window is minimised
    When the app is started again 3 times
    Then the main window was restored then focused then focused then focused
