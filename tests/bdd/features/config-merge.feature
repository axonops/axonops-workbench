# Upgrading: the user's values are carried into the layout shipped with a new
# release. The previous file is rewritten in place, so scenarios also check
# that a failed merge leaves it intact.
#
# Isolation: each scenario uses its own temporary folder, removed by the After
# hook. Safe to run in parallel.
Feature: Merging a configuration after an upgrade
  As a workbench user
  I want my settings to survive an upgrade
  So that I do not have to configure the application again

  Background:
    Given an empty workbench folder

  Scenario: User values replace the defaults of the new release
    Given a previous config file containing:
      """
      [ui]
      theme=light
      zoom=125
      """
    And a new release config file containing:
      """
      [ui]
      theme=dark
      zoom=100
      """
    When I merge the previous config into the new release layout
    Then the operation succeeds
    And the value of "theme" in section "ui" is "light"
    And the value of "zoom" in section "ui" is "125"

  Scenario: Settings introduced by the new release keep their default
    Given a previous config file containing:
      """
      [ui]
      theme=light
      """
    And a new release config file containing:
      """
      [ui]
      theme=dark
      language=en

      [updates]
      check=true
      """
    When I merge the previous config into the new release layout
    Then the value of "theme" in section "ui" is "light"
    And the value of "language" in section "ui" is "en"
    And the value of "check" in section "updates" is "true"

  Scenario: Settings removed by the new release are dropped
    Given a previous config file containing:
      """
      [ui]
      theme=light
      retired=1

      [legacy]
      flag=on
      """
    And a new release config file containing:
      """
      [ui]
      theme=dark
      """
    When I merge the previous config into the new release layout
    Then the operation succeeds
    And the key "retired" in section "ui" does not exist
    And the key "flag" in section "legacy" does not exist
    And the value of "theme" in section "ui" is "light"

  Scenario: Placeholders in user values are expanded when merged
    Given a previous config file containing:
      """
      [paths]
      base=/home/testuser
      logs=%(base)s/logs
      """
    And a new release config file containing:
      """
      [paths]
      base=/default
      logs=/default/logs
      """
    When I merge the previous config into the new release layout
    Then the value of "logs" in section "paths" is "/home/testuser/logs"

  Scenario: A previous file that is missing cannot be merged
    Given no config file exists
    And a new release config file containing:
      """
      [ui]
      theme=dark
      """
    When I merge the previous config into the new release layout
    Then the operation fails with a missing file error
    And the config file still does not exist

  Scenario: A new release file that is missing leaves the previous file intact
    Given a previous config file containing:
      """
      [ui]
      theme=light
      """
    And no new release config file exists
    When I merge the previous config into the new release layout
    Then the operation fails with a missing file error
    And the config file is unchanged

  Scenario: A malformed previous file is not overwritten
    Given a previous config file that is malformed by having a line with no separator
    And a new release config file containing:
      """
      [ui]
      theme=dark
      """
    When I merge the previous config into the new release layout
    Then the operation fails with a parse error
    And the config file is unchanged

  Scenario: A previous value that cannot be expanded stops the merge
    Given a previous config file containing:
      """
      [ui]
      theme=%(missing)s
      """
    And a new release config file containing:
      """
      [ui]
      theme=dark
      """
    When I merge the previous config into the new release layout
    Then the operation fails with an interpolation error
    And the config file is unchanged

  Scenario: Merging keeps the permissions of the previous file
    Given a config file with mode 0640 containing:
      """
      [ui]
      theme=light
      """
    And a new release config file containing:
      """
      [ui]
      theme=dark
      """
    When I merge the previous config into the new release layout
    Then the operation succeeds
    And the config file mode is 0640
