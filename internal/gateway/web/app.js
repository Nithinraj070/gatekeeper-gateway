"use strict";
const get = (id) => document.getElementById(id);
const num = new Intl.NumberFormat();
const format = (value) => num.format(value);
let previous = null;
function health(ok) {
  get("health-dot").className = "dot " + (ok ? "ok" : "bad");
  get("health-text").textContent = ok ? "Gateway online" : "Connection lost";
}
function render(data) {
  const routes = data.routes;
  const classes = [0, 0, 0, 0, 0, 0];
  let total = 0;
  for (const route of routes) {
    total += route.requests;
    for (let i = 1; i <= 5; i++) classes[i] += route.responses[i];
  }
  const now = performance.now();
  const rps = previous && total >= previous.total && data.uptime_seconds >= previous.uptime
    ? (total - previous.total) / Math.max(0.001, (now - previous.now) / 1000)
    : null;
  previous = {total, now, uptime: data.uptime_seconds};
  get("total").textContent = format(total);
  get("rps").textContent = rps === null ? "—" : rps.toFixed(1);
  get("errors").textContent = format(classes[4]) + " / " + format(classes[5]);
  get("active").textContent = format(data.in_flight) + " / " + format(data.max_in_flight);
  const seconds = Math.floor(data.uptime_seconds);
  get("uptime").textContent = "UPTIME " + Math.floor(seconds / 3600) + "H " + Math.floor(seconds % 3600 / 60) + "M " + seconds % 60 + "S";
  const bar = get("composition");
  bar.replaceChildren();
  const sum = classes.slice(2).reduce((a, b) => a + b, 0);
  for (let i = 2; i <= 5; i++) {
    get("c" + i).textContent = format(classes[i]);
    if (sum > 0 && classes[i] > 0) {
      const block = document.createElement("span");
      block.className = "c" + i;
      block.style.width = (classes[i] / sum * 100) + "%";
      block.title = i + "xx: " + classes[i];
      bar.append(block);
    }
  }
  const body = get("routes");
  body.replaceChildren();
  for (const route of routes) {
    const row = document.createElement("tr");
    for (const value of [route.name, route.upstreams ? route.available_upstreams + " / " + route.upstreams : "—", format(route.requests), format(route.responses[2]), format(route.responses[4]), format(route.responses[5]), route.requests ? route.average_ms.toFixed(2) + " ms" : "—"]) {
      const cell = document.createElement("td");
      cell.textContent = value;
      row.append(cell);
    }
    body.append(row);
  }
  get("empty").classList.toggle("visible", routes.length === 0);
}
async function tick() {
  try {
    const response = await fetch("/api/stats", {cache: "no-store", signal: AbortSignal.timeout(4000)});
    if (!response.ok) throw new Error("stats unavailable");
    render(await response.json());
    health(true);
  } catch {
    previous = null;
    health(false);
  } finally {
    setTimeout(tick, 1000);
  }
}
tick();
