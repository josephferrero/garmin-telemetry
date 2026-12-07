const instances = new Map();

function themeName() {
  return document.documentElement.dataset.theme === "light" ? "light" : "dark";
}

function palette() {
  const light = themeName() === "light";
  return {
    text: light ? "#111827" : "#e6edf3",
    muted: light ? "#5b6778" : "#8b98a8",
    grid: light ? "#e5e7eb" : "#1f2937",
    bg: "transparent"
  };
}

function applyDefaults(opt) {
  const p = palette();
  opt.backgroundColor = "transparent";
  opt.textStyle = Object.assign({ color: p.text, fontFamily: "ui-monospace, SFMono-Regular, monospace" }, opt.textStyle || {});
  if (opt.tooltip && !opt.tooltip.backgroundColor) {
    opt.tooltip.backgroundColor = themeName() === "light" ? "#ffffff" : "#121821";
    opt.tooltip.borderColor = themeName() === "light" ? "#d5dde7" : "#232d3d";
    opt.tooltip.textStyle = { color: p.text, fontSize: 12 };
  }
  return opt;
}

async function mountChart(el) {
  const url = el.dataset.chartUrl;
  if (!url || !window.echarts) return;

  const existing = instances.get(el);
  if (existing) {
    existing.dispose();
    instances.delete(el);
  }

  const chart = window.echarts.init(el);
  instances.set(el, chart);

  try {
    const res = await fetch(url, { headers: { Accept: "application/json" } });
    if (!res.ok) return;
    const raw = await res.json();
    const cellMeta = raw._cellMeta || null;
    delete raw._cellMeta;

    chart.setOption(applyDefaults(raw));

    if (el.dataset.chartGroup) {
      chart.group = el.dataset.chartGroup;
      window.echarts.connect(el.dataset.chartGroup);
    }

    if (el.dataset.corrHeatmap === "true" && cellMeta) {
      chart.on("click", (params) => {
        if (!Array.isArray(params.data)) return;
        const [colIdx, rowIdx] = params.data;
        const meta = cellMeta.find((m) => m.col === colIdx && m.row === rowIdx);
        if (!meta || !window.htmx) return;
        const target = document.getElementById("corr-drilldown");
        if (target) {
          window.htmx.ajax("GET", meta.drillUrl, { target: "#corr-drilldown", swap: "innerHTML" });
        }
      });
    }

    if (el.dataset.telemetryChart === "true") {
      chart.on("updateAxisPointer", (evt) => {
        const idx = evt?.axesInfo?.[0]?.value;
        if (typeof idx === "number" && window.__moveTrailMarker) {
          window.__moveTrailMarker(idx);
        }
      });
    }
  } catch (err) {
    console.error("chart load failed", url, err);
  }
}

async function mountTrailMap(el) {
  const trackURL = el.dataset.trackUrl;
  const styleURL = el.dataset.styleUrl;
  if (!trackURL || el.dataset.mounted === "1") return;
  el.dataset.mounted = "1";

  try {
    const [res, maplibregl] = await Promise.all([
      fetch(trackURL),
      import("/static/vendor/maplibre-gl.mjs")
    ]);
    if (!res.ok) return;
    const data = await res.json();
    if (!data.coordinates || data.coordinates.length < 2) {
      el.innerHTML = '<div style="padding:16px;color:var(--muted)">No GPS coordinates recorded.</div>';
      return;
    }

    const coords = data.coordinates;
    const bounds = coords.reduce(
      (b, c) => [
        [Math.min(b[0][0], c[0]), Math.min(b[0][1], c[1])],
        [Math.max(b[1][0], c[0]), Math.max(b[1][1], c[1])]
      ],
      [[coords[0][0], coords[0][1]], [coords[0][0], coords[0][1]]]
    );

    const map = new maplibregl.Map({
      container: el,
      style: styleURL || "https://tiles.openfreemap.org/styles/positron",
      center: coords[0],
      zoom: 12
    });
    map.addControl(new maplibregl.NavigationControl(), "top-right");

    map.on("load", () => {
      map.addSource("route", {
        type: "geojson",
        data: {
          type: "Feature",
          geometry: { type: "LineString", coordinates: coords }
        }
      });
      map.addLayer({
        id: "route-line",
        type: "line",
        source: "route",
        paint: { "line-color": "#38bdf8", "line-width": 4, "line-opacity": 0.9 }
      });
      map.addSource("cursor", {
        type: "geojson",
        data: { type: "Point", coordinates: coords[0] }
      });
      map.addLayer({
        id: "cursor-dot",
        type: "circle",
        source: "cursor",
        paint: {
          "circle-radius": 7,
          "circle-color": "#fb7185",
          "circle-stroke-width": 2,
          "circle-stroke-color": "#ffffff"
        }
      });
      map.fitBounds(bounds, { padding: 36, duration: 0 });
    });

    window.__moveTrailMarker = (idx) => {
      const src = map.getSource("cursor");
      if (src && coords[idx]) {
        src.setData({ type: "Point", coordinates: coords[idx] });
      }
    };
  } catch (err) {
    console.error("map mount failed", err);
  }
}

function hydrateAll(root = document) {
  window.__moveTrailMarker = null;
  for (const [el, chart] of instances.entries()) {
    if (!document.body.contains(el)) {
      chart.dispose();
      instances.delete(el);
    }
  }
  root.querySelectorAll("[data-chart-url]").forEach((el) => mountChart(el));
  root.querySelectorAll("[data-track-url]").forEach((el) => mountTrailMap(el));
}

function initTheme() {
  const saved = localStorage.getItem("telemetry-theme");
  if (saved === "light" || saved === "dark") {
    document.documentElement.dataset.theme = saved;
  }
  document.addEventListener("click", (e) => {
    const btn = e.target.closest("[data-toggle-theme]");
    if (!btn) return;
    const next = themeName() === "light" ? "dark" : "light";
    document.documentElement.dataset.theme = next;
    localStorage.setItem("telemetry-theme", next);
    hydrateAll(document);
  });
}

const ro = new ResizeObserver(() => {
  for (const chart of instances.values()) {
    chart.resize();
  }
});
ro.observe(document.documentElement);

document.addEventListener("DOMContentLoaded", () => {
  initTheme();
  hydrateAll(document);
});

// htmx 4 fires standardized htmx:after:swap event.
document.addEventListener("htmx:after:swap", (e) => {
  const target = e.target instanceof Element ? e.target : document;
  hydrateAll(target);
});
