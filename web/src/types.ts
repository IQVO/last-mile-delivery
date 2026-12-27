/** Wire types of apis/openapi.yaml (camelCase, as the REST contract names them). */

export const WAVE_STATES = ["OPEN", "INDUCTION_CLOSED", "DISPATCHED", "COMPLETED", "CANCELLED"] as const;
export type WaveState = (typeof WAVE_STATES)[number];

export const ROUTE_STATES = ["PLANNED", "OUT_FOR_DELIVERY", "COMPLETED", "UNASSIGNED", "UNCOVERED"] as const;
export type RouteState = (typeof ROUTE_STATES)[number];

export const OUTCOMES = ["DELIVERED", "FAILED"] as const;
export type Outcome = (typeof OUTCOMES)[number];

/** A delivery wave as returned by GET /waves and every wave write. */
export interface DeliveryWave {
  waveId: string;
  stationNodeId: string;
  serviceDate: string;
  inductCutoffAt: string;
  windowStart: string;
  windowEnd: string;
  stopCapacity: number;
  assignedStops: number;
  remainingStops: number;
  state: WaveState;
  /** Present only on a CANCELLED wave. */
  cancelReason?: string;
  /** The declared marginal cost of one stop, integer cents (0 until declared). */
  costPerStopCents: number;
  /** The declared marginal greenhouse emission of one stop, grams of CO2 equivalent (0 until declared). */
  gCo2ePerStop: number;
}

/** One stop of a wave: the packages sharing a stopKey (GET /waves/{waveId}/stops). */
export interface WaveStop {
  stopKey: string;
  /** Present when the label data carried it. */
  destinationPostalPrefix?: string;
  trackingNumbers: string[];
}

/** One stop of a route with its derived outcome (empty until decided). */
export interface Stop {
  stopNo: number;
  trackingNumbers: string[];
  outcome?: Outcome;
}

/** One recorded delivery attempt of a route. */
export interface Attempt {
  routeId: string;
  trackingNumber: string;
  outcome: Outcome;
  failureReason?: string;
  at: string;
}

export type OfferState = "OPEN" | "ACCEPTED" | "DECLINED" | "EXPIRED";

/** One offer of a route to a partner (ADR 0025). */
export interface Offer {
  offerId: string;
  dspId: string;
  rank: number;
  state: OfferState;
  offeredAt: string;
  expiresAt: string;
}

/** A route with its stops and attempts, as returned by GET /routes/{routeId}. */
export interface Route {
  routeId: string;
  waveId: string;
  /** Absent on an UNASSIGNED or UNCOVERED route (ADR 0025). */
  dspId?: string;
  stationNodeId: string;
  state: RouteState;
  stopCount: number;
  stops: Stop[];
  attempts: Attempt[];
  /** Absent on a route never offered. */
  offers?: Offer[];
}
