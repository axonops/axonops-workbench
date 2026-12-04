# A key or certificate file picked for a connection is redeemed by the main
# process into an opaque reference. The page holds the reference, never the
# content or a path, and hands it to the save, the test and the connect, where
# the content is resolved. Saved content goes only through the encrypted-secret
# path. A secure connection bundle cannot be opened by the CQL service, so it is
# refused before the grant is used.
#
# Isolation: each scenario works in its own temporary workbench folder and a
# folder of picked files outside it, both removed in the After hook.
# Scenarios are parallel-safe.
Feature: Picked key and certificate files behind the IPC layer
  As a workbench user
  I want to pick an SSH key or a TLS file once and use it to test and save a connection
  So that the app keeps it safely and the page never sees its content or my folders

  Background:
    Given an empty workbench folder
    And the ipc layer over the real files, crypto and keychain services
    And a workspace "Main" exists with the ID "workspace-abc1234567"

  Scenario: A picked SSH key is staged as a reference that carries nothing else
    Given a picked file "id_test" holding an SSH key marked "KEY-BODY-MARK-5521"
    When the main window picks the file "id_test"
    And the main window stages the picked file as "sshKey"
    Then the call succeeds
    And the answer is only a reference
    And the answer does not contain "KEY-BODY-MARK-5521"
    And the answer does not hold the picked folder

  Scenario: A staged SSH key is kept encrypted with the connection and never reaches a file or an answer
    Given a picked file "id_test" holding an SSH key marked "KEY-BODY-MARK-5521"
    And the main window picks the file "id_test"
    And the main window stages the picked file as "sshKey"
    When the main window saves the connection "Tunnelled" with the id "connection-cccc333333" and the staged "sshKey"
    Then the call succeeds
    And the answer does not contain "KEY-BODY-MARK-5521"
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then the listed connection "Tunnelled" has its "sshPrivatekey" secret as a ciphertext
    And the answer does not contain "KEY-BODY-MARK-5521"
    And the answer does not contain "BEGIN"
    And no file in the workbench folder contains "KEY-BODY-MARK-5521"
    And the keychain entry of the connection "connection-cccc333333" holds only ciphertexts

  Scenario: A reference is used up by the save that took it
    Given a picked file "id_test" holding an SSH key marked "KEY-BODY-MARK-5521"
    And the main window picks the file "id_test"
    And the main window stages the picked file as "sshKey"
    And the main window saves the connection "Tunnelled" with the id "connection-cccc333333" and the staged "sshKey"
    When the main window saves the connection "Again" with the id "connection-dddd444444" and the staged "sshKey"
    Then the call is refused
    And the refusal does not contain "KEY-BODY-MARK-5521"

  Scenario: A reference that was never issued is refused and nothing is saved
    When the main window saves the connection "Fake" with the id "connection-eeee555555" and a made-up reference
    Then the call is refused
    When the main window invokes "connections:list" with the payload {"workspaceId":"workspace-abc1234567"}
    Then 0 connections are listed

  Scenario: A picked file that is not a key is refused without echoing it
    Given a picked file "notes.txt" holding "my private notes"
    When the main window picks the file "notes.txt"
    And the main window stages the picked file as "sshKey"
    Then the call is refused
    And the refusal does not contain "private notes"
    And the refusal does not hold the picked folder

  Scenario: A certificate is not accepted as a private key
    Given a picked file "ca.pem" holding "-----BEGIN CERTIFICATE-----\nCA-BODY-MARK\n-----END CERTIFICATE-----\n"
    When the main window picks the file "ca.pem"
    And the main window stages the picked file as "sshKey"
    Then the call is refused

  Scenario: A secure connection bundle is refused as unsupported
    Given a picked file "bundle.zip" holding "PK-zip-bytes"
    When the main window picks the file "bundle.zip"
    And the main window stages the picked file as "scb"
    Then the call is refused
    And the refusal does not hold the picked folder

  Scenario: Only the main window can stage a file
    Given a picked file "id_test" holding an SSH key marked "KEY-BODY-MARK-5521"
    And the main window picks the file "id_test"
    When the intro window stages the picked file as "sshKey"
    Then the call is refused for this window
