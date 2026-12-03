# Where the configuration file lives. Pure computation, nothing is persisted.
# Paths are compared with forward slashes so the scenarios hold on any host.
Feature: Configuration file location
  As a workbench user
  I want the configuration kept in a predictable place for my platform
  So that I can find, back up and share it

  Scenario Outline: The location depends on the platform and the kind of build
    When the config file location is resolved for <platform> in a <build> build
    Then the config file location is "<location>"

    Examples:
      | platform | build       | location                                         |
      | linux    | packaged    | /home/testuser/.axonops-workbench/config/app-config.cfg |
      | darwin   | packaged    | /home/testuser/.axonops-workbench/config/app-config.cfg |
      | windows  | packaged    | /home/testuser/axonops-workbench/config/app-config.cfg  |
      | linux    | development | /opt/workbench/config/app-config.cfg             |
      | windows  | development | /opt/workbench/config/app-config.cfg             |
