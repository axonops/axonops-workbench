# A release can introduce settings. A configuration file made by an earlier
# release lacks them, so the workbench adds each missing one with its default
# at start. What is in the file stays: values the user changed, comments, the
# order of the lines, and keys this release does not know. The file is written
# only when something was added, whole or not at all, with mode 0600.
#
# Isolation: each scenario uses its own temporary folder, removed by the After
# hook. Safe to run in parallel.
Feature: Configuration upgrade
  As a workbench user who updated the application
  I want the settings the new release introduced to appear in my configuration
  So that they take their defaults without my own settings being touched

  Background:
    Given an empty workbench folder
    And the config folder exists

  Scenario: Missing keys are added to their section and nothing else changes
    Given a config file containing:
      """
      # settings of this machine
      [ui]
      theme=dark
      ; keep this one
      language=fr

      [updates]
      checkForUpdates=false
      """
    When the workbench upgrades its configuration from these defaults:
      """
      [ui]
      theme=light
      language=en
      fontSize=14

      [updates]
      checkForUpdates=true
      autoUpdate=true

      [features]
      previewBlob=true
      """
    Then the operation succeeds
    And the upgrade added 3 settings
    And the config file mode is 0600
    And the config file reads:
      """
      # settings of this machine
      [ui]
      theme=dark
      ; keep this one
      language=fr
      fontSize=14

      [updates]
      checkForUpdates=false
      autoUpdate=true

      [features]
      previewBlob=true

      """
    And the value of "theme" in section "ui" is "dark"
    And the value of "checkForUpdates" in section "updates" is "false"

  Scenario: A file that has everything is not written
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When the workbench upgrades its configuration from these defaults:
      """
      [ui]
      theme=light
      """
    Then the operation succeeds
    And the upgrade added 0 settings
    And the config file is unchanged

  Scenario: An empty value the user chose is not replaced by the default
    Given a config file containing:
      """
      [features]
      cqlSnippetsAuthorName=
      """
    When the workbench upgrades its configuration from these defaults:
      """
      [features]
      cqlSnippetsAuthorName=Someone
      """
    Then the upgrade added 0 settings
    And the value of "cqlSnippetsAuthorName" in section "features" is ""

  Scenario: Keys the release no longer knows are kept
    Given a config file containing:
      """
      [ui]
      theme=dark
      retired=1

      [removed]
      x=1
      """
    When the workbench upgrades its configuration from these defaults:
      """
      [ui]
      theme=light
      language=en
      """
    Then the upgrade added 1 setting
    And the value of "retired" in section "ui" is "1"
    And the value of "x" in section "removed" is "1"
    And the value of "language" in section "ui" is "en"

  Scenario: A file with Windows line endings keeps them
    Given a config file with Windows line endings containing:
      """
      [ui]
      theme=dark
      """
    When the workbench upgrades its configuration from these defaults:
      """
      [ui]
      theme=light
      language=en
      """
    Then the upgrade added 1 setting
    And the value of "language" in section "ui" is "en"
    And the config file still has Windows line endings

  Scenario: A file that cannot be read is left as it is
    Given a config file that is malformed by having a line with no separator
    When the workbench upgrades its configuration from these defaults:
      """
      [ui]
      language=en
      """
    Then the operation fails
    And the config file is unchanged

  Scenario: Defaults that cannot be read change nothing
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    When the workbench upgrades its configuration from these defaults:
      """
      language=before any section
      """
    Then the operation fails
    And the config file is unchanged

  Scenario: A missing file is not created by the upgrade
    Given no config file exists
    When the workbench upgrades its configuration from these defaults:
      """
      [ui]
      language=en
      """
    Then the operation fails
    And the config file still does not exist

  Scenario: Upgrading twice changes nothing the second time
    Given a config file containing:
      """
      [ui]
      theme=dark
      """
    And the workbench upgrades its configuration from these defaults:
      """
      [ui]
      theme=light
      language=en
      """
    When the workbench upgrades its configuration from these defaults:
      """
      [ui]
      theme=light
      language=en
      """
    Then the upgrade added 0 settings
