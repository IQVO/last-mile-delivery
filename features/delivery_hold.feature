Feature: A delivery hold before induction
  A shopper asked for a later day (ADR 0026). The station holds the package
  until that date while it has not arrived; after arrival it is too late.

  Background:
    Given a delivery station "node-ds-01"
    And a wave "wave-1" with its cutoff in 2 hours and capacity 5

  Scenario: A hold accepted before arrival makes the package join the later wave
    When a delivery change "c-1" holds assignment "a-1" with package "TRK-1" until "2026-10-26"
    And the package "TRK-1" arrives at the station
    Then the event "DeliveryHoldAccepted" was published for package "a-1"
    And the package "TRK-1" is not inducted in wave "wave-1"
    And exactly 0 "PackageInductionDeferred" events were published
    When the planner schedules a wave "wave-2" dated "2026-10-26" with its cutoff in 50 hours
    Then the package "TRK-1" is inducted in wave "wave-2"

  Scenario: A wave before the hold date leaves the package waiting
    When a delivery change "c-1" holds assignment "a-1" with package "TRK-1" until "2026-10-26"
    And the package "TRK-1" arrives at the station
    And the planner schedules a wave "wave-2" dated "2026-10-25" with its cutoff in 26 hours
    Then the package "TRK-1" is "AT_STATION"
    And the package "TRK-1" is not inducted in wave "wave-2"

  Scenario: A package already at the station can not be held
    Given the package "TRK-1" arrives at the station
    When a delivery change "c-1" holds assignment "a-1" with package "TRK-1" until "2026-10-26"
    Then the event "DeliveryHoldRefused" was published for package "a-1"
    And the package "TRK-1" is inducted in wave "wave-1"

  Scenario: A date that has passed is refused
    When a delivery change "c-1" holds assignment "a-1" with package "TRK-1" until "2026-10-20"
    Then the event "DeliveryHoldRefused" was published for package "a-1"

  Scenario: Without a hold a package is inducted as before
    When the package "TRK-1" arrives at the station
    Then the package "TRK-1" is inducted in wave "wave-1"
