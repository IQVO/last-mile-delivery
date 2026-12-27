Feature: Route offers (ADR 0025)
  A route planned without a partner is offered to the planner's ranked
  candidates one at a time, until one accepts.

  Background:
    Given a delivery station "node-ds-01"
    And a wave "wave-1" with its cutoff in 2 hours and capacity 5
    And a partner "dsp-1" with a van of 2
    And a partner "dsp-2" with a van of 2
    And the package "TRK-1" arrives at the station
    And the package "TRK-2" arrives at the station
    And induction of wave "wave-1" is closed
    And the client posts to "/routes" with a fresh key and body:
      """
      {"waveId":"wave-1","stops":[{"stopNo":1,"trackingNumbers":["TRK-1"]},{"stopNo":2,"trackingNumbers":["TRK-2"]}]}
      """

  Scenario: The first candidate accepts
    When the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1","dsp-2"]}
      """
    Then the response is 201
    And the response field "offers.0.state" is "OPEN"
    And the response field "offers.0.dspId" is "dsp-1"
    And the response field "offers.0.expiresAt" is "2026-10-24T06:15:00Z"
    And exactly 1 "RouteOffered" event was published
    When the client posts to "/routes/route-1/offers/offer-1/acceptances" with a fresh key
    Then the response is 200
    And the response field "state" is "PLANNED"
    And the response field "dspId" is "dsp-1"
    And exactly 1 "RouteOfferAccepted" event was published
    And exactly 1 "RoutePlanned" event was published
    When the client posts to "/routes/route-1/offers/offer-1/declines" with a fresh key
    Then the response problem is "offer-not-open"

  Scenario: The first declines, the second accepts and starts
    Given the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1","dsp-2"]}
      """
    When the client posts to "/routes/route-1/offers/offer-1/declines" with a fresh key
    Then the response is 200
    And the response field "state" is "UNASSIGNED"
    And the response field "offers.1.dspId" is "dsp-2"
    And the response field "offers.1.rank" is "2"
    And exactly 1 "RouteOfferDeclined" event was published
    And exactly 2 "RouteOffered" events were published
    When the client posts to "/waves/wave-1/dispatches" with a fresh key
    And the client posts to "/routes/route-1/offers/offer-2/acceptances" with a fresh key
    Then the response field "state" is "PLANNED"
    When the client posts to "/routes/route-1/starts" with a fresh key
    Then the response is 200
    And the response field "state" is "OUT_FOR_DELIVERY"

  Scenario: Only one offer is open at a time
    Given the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1"]}
      """
    When the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-2"]}
      """
    Then the response is 409
    And the response problem is "offers-already-open"

  Scenario: An offer cannot be accepted after its deadline
    Given the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1"],"offerTtlSeconds":60}
      """
    And the time is 06:01
    When the client posts to "/routes/route-1/offers/offer-1/acceptances" with a fresh key
    Then the response problem is "offer-expired"
    And exactly 0 "RoutePlanned" events were published

  Scenario: The first offer expires and the second candidate accepts
    Given the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1","dsp-2"],"offerTtlSeconds":60}
      """
    And the time is 06:01
    When the offer sweep runs
    Then exactly 1 "RouteOfferExpired" event was published
    And exactly 2 "RouteOffered" events were published
    When the client posts to "/routes/route-1/offers/offer-2/acceptances" with a fresh key
    Then the response field "state" is "PLANNED"
    And the response field "dspId" is "dsp-2"

  Scenario: With no partner left the route is uncovered and its packages can be planned again
    Given the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1"],"offerTtlSeconds":60}
      """
    And the time is 06:01
    When the offer sweep runs
    Then route "route-1" is "UNCOVERED"
    And exactly 1 "RouteUncovered" event was published
    When the client posts to "/routes" with a fresh key and body:
      """
      {"waveId":"wave-1","dspId":"dsp-2","stops":[{"stopNo":1,"trackingNumbers":["TRK-1"]},{"stopNo":2,"trackingNumbers":["TRK-2"]}]}
      """
    Then the response is 201

  Scenario: The last decline in a dispatched wave moves the packages on and completes the wave
    Given a wave "wave-2" with its cutoff in 20 hours and capacity 5
    And the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1"]}
      """
    And the planner dispatches wave "wave-1"
    When the client posts to "/routes/route-1/offers/offer-1/declines" with a fresh key
    Then the response field "state" is "UNCOVERED"
    And exactly 1 "RouteUncovered" event was published
    And the package "TRK-1" is inducted in wave "wave-2"
    And wave "wave-1" is "COMPLETED"

  Scenario: A partner deactivated with an open offer is skipped
    Given a partner "dsp-3" for the station "node-ds-01" with a van of 2
    And the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1","dsp-2","dsp-3"]}
      """
    And the partner "dsp-1" is deactivated
    And the partner "dsp-2" is deactivated
    When the offer sweep runs
    Then exactly 1 "RouteOfferExpired" event was published
    And the "RouteOffered" event for route "route-1" has "dspId" "dsp-3"

  Scenario: A route never offered is uncovered once the delivery window ends
    Given the time is 20:00
    When the offer sweep runs
    Then route "route-1" is "UNCOVERED"

  Scenario: A candidate of another station is refused before anything is offered
    Given a delivery station "node-ds-02"
    And a partner "dsp-3" for the station "node-ds-02" with a van of 2
    When the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1","dsp-3"]}
      """
    Then the response problem is "partner-station-mismatch"
    And exactly 0 "RouteOffered" events were published

  Scenario: A candidate whose van is too small is refused before anything is offered
    Given a partner "dsp-3" for the station "node-ds-01" with a van of 1
    When the client posts to "/routes/route-1/offers" with a fresh key and body:
      """
      {"rankedDspIds":["dsp-1","dsp-3"]}
      """
    Then the response problem is "route-over-capacity"
    And exactly 0 "RouteOffered" events were published
