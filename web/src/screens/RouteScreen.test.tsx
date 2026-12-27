import { MemoryRouter, Route, Routes } from "react-router-dom";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { RouteLookupScreen, RouteScreen } from "./RouteScreen";
import { json, mockApi, problem } from "../test/fetchMock";
import { route } from "../test/fixtures";

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/routes" element={<RouteLookupScreen />} />
        <Route path="/routes/:routeId" element={<RouteScreen />} />
      </Routes>
    </MemoryRouter>,
  );
}

describe("RouteLookupScreen", () => {
  it("navigates to the route once an id is typed", async () => {
    mockApi({ "GET /routes/route-1": json(route()) });
    renderAt("/routes");
    const user = userEvent.setup();
    await user.type(screen.getByLabelText("Route"), "route-1");
    await user.click(screen.getByRole("button", { name: "View route" }));
    expect(await screen.findByRole("heading", { name: "Route route-1" })).toBeInTheDocument();
  });

  it("disables the button for an empty id", () => {
    renderAt("/routes");
    expect(screen.getByRole("button", { name: "View route" })).toBeDisabled();
  });
});

describe("RouteScreen", () => {
  it("shows the route, its stops and its attempts", async () => {
    mockApi({ "GET /routes/route-1": json(route()) });
    renderAt("/routes/route-1");
    expect(await screen.findByRole("heading", { name: "Route route-1" })).toBeInTheDocument();
    expect(screen.getByText("dsp-1")).toBeInTheDocument();
    expect(screen.getAllByText("TRK-91").length).toBe(2); // once in the stops, once in the attempts
    expect(screen.getByText("pending")).toBeInTheDocument();
    expect(screen.getByText("2026-10-24 13:00:00Z")).toBeInTheDocument();
  });

  it("shows an unassigned route without a partner", async () => {
    mockApi({ "GET /routes/route-3": json(route({ routeId: "route-3", state: "UNASSIGNED", dspId: undefined, attempts: [] })) });
    renderAt("/routes/route-3");
    expect(await screen.findByText("UNASSIGNED")).toBeInTheDocument();
    expect(screen.getByText("Partner").nextElementSibling).toHaveTextContent("—");
  });

  it("shows the open offer and the earlier answers, without offer ids", async () => {
    const at = { offeredAt: "2026-10-24T09:00:00Z", expiresAt: "2026-10-24T09:15:00Z" };
    mockApi({
      "GET /routes/route-4": json(
        route({
          routeId: "route-4",
          state: "UNASSIGNED",
          dspId: undefined,
          attempts: [],
          offers: [
            { offerId: "offer-1", dspId: "dsp-7", rank: 1, state: "DECLINED", ...at },
            { offerId: "offer-2", dspId: "dsp-8", rank: 2, state: "OPEN", ...at },
          ],
        }),
      ),
    });
    renderAt("/routes/route-4");
    expect(await screen.findByText("Waiting for dsp-8 to answer until 2026-10-24 09:15:00Z.")).toBeInTheDocument();
    expect(screen.getByText("DECLINED")).toBeInTheDocument();
    expect(screen.queryByText("offer-2")).not.toBeInTheDocument();
  });

  it.each([
    ["UNASSIGNED", "Not offered to any partner yet."],
    ["UNCOVERED", "No partner took this route. Its packages are no longer held by it."],
  ] as const)("says where an %s route without offers stands", async (state, text) => {
    mockApi({ "GET /routes/route-5": json(route({ routeId: "route-5", state, dspId: undefined, attempts: [] })) });
    renderAt("/routes/route-5");
    expect(await screen.findByText(text)).toBeInTheDocument();
  });

  it("names the partner that accepted, and shows no panel on a route never offered", async () => {
    const at = { offeredAt: "2026-10-24T09:00:00Z", expiresAt: "2026-10-24T09:15:00Z" };
    mockApi({
      "GET /routes/route-6": json(route({ routeId: "route-6", state: "PLANNED", attempts: [], offers: [{ offerId: "offer-1", dspId: "dsp-1", rank: 1, state: "ACCEPTED", ...at }] })),
      "GET /routes/route-1": json(route()),
    });
    const { unmount } = renderAt("/routes/route-6");
    expect(await screen.findByText("Accepted by dsp-1.")).toBeInTheDocument();
    unmount();
    renderAt("/routes/route-1");
    expect(await screen.findByRole("heading", { name: "Route route-1" })).toBeInTheDocument();
    expect(await screen.findByText("pending")).toBeInTheDocument();
    expect(screen.queryByText("Offers")).not.toBeInTheDocument();
  });

  it("renders the not-found problem of an unknown route", async () => {
    mockApi({ "GET /routes/route-9": problem(404, "not-found", "Resource not found", "route route-9 does not exist") });
    renderAt("/routes/route-9");
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("route route-9 does not exist");
  });

  it("keeps a failed attempt's reason visible", async () => {
    mockApi({
      "GET /routes/route-2": json(
        route({
          routeId: "route-2",
          state: "OUT_FOR_DELIVERY",
          stops: [{ stopNo: 1, trackingNumbers: ["TRK-77"], outcome: "FAILED" }],
          attempts: [{ routeId: "route-2", trackingNumber: "TRK-77", outcome: "FAILED", failureReason: "recipient absent", at: "2026-10-24T15:00:00Z" }],
        }),
      ),
    });
    renderAt("/routes/route-2");
    expect(await screen.findByText("recipient absent")).toBeInTheDocument();
    expect(screen.getAllByText("FAILED").length).toBe(2); // the stop outcome and the attempt
  });
});
