const THEME_KEY = "telemetry-theme";
const SLEEP_CLICK_TYPES = new Set(["sleep-ribbon", "sleep-stages", "overnight-recovery"]);
const AUTONOMIC_SKIP = new Set(["HRV -1SD", "HRV ±1SD", "RHR -1SD", "RHR ±1SD"]);
const HR_SKIP = new Set(["Min HR", "Daily Min–Max", "Daily Min-Max"]);

const instances = new Map();
let themeBound = false;

function applySavedTheme() {
  try {
    const saved = localStorage.getItem(THEME_KEY);
    if (saved === "light" || saved === "dark") {
      document.documentElement.dataset.theme = saved;
    }
  } catch {
    // Ignore storage access errors in restricted contexts.
  }
}

// Apply saved theme immediately on module load to prevent dark/light flash.
applySavedTheme();

function themeName() {
  return document.documentElement.dataset.theme === "light" ? "light" : "dark";
}

function palette() {
  const light = themeName() === "light";
  return {
    light,
    text: light ? "#0f172a" : "#f1f5f9",
    muted: light ? "#475569" : "#94a3b8",
    surface: light ? "#ffffff" : "#101722",
    border: light ? "#c5d1df" : "rgba(255, 255, 255, 0.14)",
    split: light ? "rgba(15, 23, 42, 0.08)" : "rgba(255, 255, 255, 0.08)",
    tooltipBg: light ? "rgba(255, 255, 255, 0.96)" : "rgba(16, 23, 34, 0.94)",
    tooltipShadow: light ? "0 8px 24px rgba(15, 23, 42, 0.1)" : "0 10px 28px rgba(0, 0, 0, 0.45)",
    calEmpty: light ? "#eef2f6" : "#171f2b",
    mono: "ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace",
    sans: '-apple-system, BlinkMacSystemFont, "Segoe UI", Inter, Roboto, sans-serif'
  };
}

function inferChartType(url) {
  if (!url) return "";
  const path = url.split("?")[0];
  const segments = path.split("/").filter(Boolean);
  const idx = segments.indexOf("charts");
  if (idx === -1 || idx + 1 >= segments.length) return "";
  return segments[idx + 1];
}

function esc(val) {
  return String(val ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

function formatOffset1800(val) {
  if (val === null || val === undefined || val === "" || !Number.isFinite(Number(val))) return "—";
  const totalMin = ((Math.round(Number(val)) + 18 * 60) % (24 * 60) + 24 * 60) % (24 * 60);
  const hh = String(Math.floor(totalMin / 60)).padStart(2, "0");
  const mm = String(totalMin % 60).padStart(2, "0");
  return `${hh}:${mm}`;
}

function formatDurMin(mins) {
  if (mins === null || mins === undefined || !Number.isFinite(Number(mins))) return "—";
  const m = Math.max(0, Math.round(Number(mins)));
  const h = Math.floor(m / 60);
  const rem = m % 60;
  return `${h}h ${String(rem).padStart(2, "0")}m`;
}

function formatUTCTime(ms) {
  if (ms === null || ms === undefined || !Number.isFinite(Number(ms))) return "—";
  const d = new Date(Number(ms));
  const hh = String(d.getUTCHours()).padStart(2, "0");
  const mm = String(d.getUTCMinutes()).padStart(2, "0");
  return `${hh}:${mm}`;
}

function fmtSigned(v, decimals = 1) {
  const n = Number(v);
  if (!Number.isFinite(n)) return "—";
  const sign = n > 0 ? "+" : "";
  return `${sign}${n.toFixed(decimals)}`;
}

function rawVal(item) {
  if (!item) return null;
  if (item.value !== undefined) return item.value;
  if (item.data && typeof item.data === "object" && !Array.isArray(item.data) && "value" in item.data) {
    return item.data.value;
  }
  return item.data ?? null;
}

function isMissing(v) {
  return v === null || v === undefined || v === "" || v === "-" || (typeof v === "number" && !Number.isFinite(v));
}

function yScalar(item) {
  const v = rawVal(item);
  if (Array.isArray(v)) return v.length > 1 ? v[1] : v[0];
  return v;
}

function dotHtml(color) {
  const c = typeof color === "string" ? color : "#94a3b8";
  return `<span style="display:inline-block;width:8px;height:8px;border-radius:50%;background:${esc(c)};margin-right:7px;flex-shrink:0"></span>`;
}

function tipHead(title, sub) {
  const subHtml = sub ? `<span style="font-size:11px;opacity:0.7;font-weight:400">${esc(sub)}</span>` : "";
  return `<div style="display:flex;align-items:baseline;justify-content:space-between;gap:14px;margin-bottom:6px;padding-bottom:5px;border-bottom:1px solid rgba(148,163,184,0.2)"><strong style="font-size:12.5px;font-weight:600">${esc(title)}</strong>${subHtml}</div>`;
}

function tipRow(color, label, value) {
  return `<div style="display:flex;align-items:center;justify-content:space-between;gap:16px;line-height:1.65;font-size:12px"><span style="display:inline-flex;align-items:center;opacity:0.84">${color ? dotHtml(color) : ""}${esc(label)}</span><span style="font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-weight:600;font-variant-numeric:tabular-nums">${esc(value)}</span></div>`;
}

function tipHint(text) {
  return `<div style="margin-top:6px;padding-top:5px;border-top:1px solid rgba(148,163,184,0.16);font-size:11px;opacity:0.68">${esc(text)}</div>`;
}

function inferQuadrant(hrvZ, rhrZ) {
  if (hrvZ >= 0 && rhrZ <= 0) return "Primed";
  if (hrvZ >= 0 && rhrZ > 0) return "Aroused";
  if (hrvZ < 0 && rhrZ <= 0) return "Fatigued";
  return "Strained";
}

function buildTooltipFormatter(chartType, opt, meta) {
  switch (chartType) {
    case "autonomic":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const date = list[0]?.axisValue || list[0]?.name || "";
        const rows = [];
        for (const p of list) {
          if (!p || AUTONOMIC_SKIP.has(p.seriesName)) continue;
          const v = yScalar(p);
          if (isMissing(v)) continue;
          const name = p.seriesName || "";
          let unit = "";
          if (/hrv/i.test(name)) unit = " ms";
          else if (/rhr/i.test(name)) unit = " bpm";
          else if (/trimp/i.test(name)) unit = " TRIMP";
          else if (/stress/i.test(name)) unit = " stress";
          rows.push(tipRow(p.color, name, `${v}${unit}`));
        }
        return tipHead(date) + (rows.length ? rows.join("") : tipRow("", "Status", "No telemetry"));
      };

    case "heart-rate":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const date = list[0]?.axisValue || list[0]?.name || "";
        const rows = [];
        for (const p of list) {
          if (!p || HR_SKIP.has(p.seriesName)) continue;
          const v = yScalar(p);
          if (isMissing(v)) continue;
          rows.push(tipRow(p.color, p.seriesName, `${v} bpm`));
        }
        return tipHead(date) + (rows.length ? rows.join("") : tipRow("", "Heart Rate", "No data"));
      };

    case "quadrant":
      return (params) => {
        const p = Array.isArray(params) ? params[0] : params;
        const val = rawVal(p);
        if (!Array.isArray(val) || val.length < 2) return "";
        const rhrZ = Number(val[0]);
        const hrvZ = Number(val[1]);
        const date = val[2] || p.name || p.seriesName || "Point";
        const quadrant = val[3] || inferQuadrant(hrvZ, rhrZ);
        return (
          tipHead(date, p.seriesName) +
          tipRow(p.color, "Quadrant", quadrant) +
          tipRow("#34d399", "HRV vs baseline", `${fmtSigned(hrvZ, 2)} SD`) +
          tipRow("#fb7185", "RHR vs baseline", `${fmtSigned(rhrZ, 2)} SD`)
        );
      };

    case "sleep-ribbon":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const date = list[0]?.axisValue || list[0]?.name || "";
        const bedItem = list.find((p) => /bedtime|start/i.test(p.seriesName || "")) || list[0];
        const durItem = list.find((p) => /window|duration/i.test(p.seriesName || "")) || list[1];
        const midItem = list.find((p) => /midpoint/i.test(p.seriesName || "")) || list[2];
        const start = Number(yScalar(bedItem));
        const dur = Number(yScalar(durItem));
        if (!Number.isFinite(start) || !Number.isFinite(dur)) {
          return tipHead(date) + tipRow("", "Sleep timing", "No data");
        }
        const midRaw = Number(yScalar(midItem));
        const mid = Number.isFinite(midRaw) ? midRaw : start + dur / 2;
        return (
          tipHead(date) +
          tipRow("#818cf8", "Bedtime", formatOffset1800(start)) +
          tipRow("#38bdf8", "Wake", formatOffset1800(start + dur)) +
          tipRow("#34d399", "Duration", formatDurMin(dur)) +
          tipRow("#fbbf24", "Midpoint", formatOffset1800(mid)) +
          tipHint("Click to inspect night")
        );
      };

    case "overnight-recovery":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const date = list[0]?.axisValue || list[0]?.name || "";
        const rows = [];
        let nadirBPM = null;
        let nadirClock = null;
        for (const p of list) {
          if (!p) continue;
          const v = yScalar(p);
          const name = p.seriesName || "";
          const raw = rawVal(p);
          if (/nadir.*bpm|bpm.*nadir|nadir hr/i.test(name)) {
            if (!isMissing(v)) nadirBPM = v;
            continue;
          }
          if (/nadir|clock/i.test(name)) {
            if (!isMissing(v)) nadirClock = formatOffset1800(v);
            if (p.data && typeof p.data === "object" && !Array.isArray(p.data) && !isMissing(p.data.bpm)) {
              nadirBPM = p.data.bpm;
            } else if (Array.isArray(raw) && raw.length >= 3 && !isMissing(raw[2])) {
              nadirBPM = raw[2];
            }
            continue;
          }
          if (isMissing(v)) continue;
          if (/slope/i.test(name)) {
            rows.push(tipRow(p.color, name, `${fmtSigned(v, 1)} ms`));
          } else if (/hrv|half/i.test(name)) {
            rows.push(tipRow(p.color, name, `${v} ms`));
          } else {
            rows.push(tipRow(p.color, name, String(v)));
          }
        }
        if (nadirBPM === null && meta?.nadirBPM && date in meta.nadirBPM) {
          nadirBPM = meta.nadirBPM[date];
        }
        if (nadirClock !== null || nadirBPM !== null) {
          const parts = [];
          if (nadirBPM !== null) parts.push(`${nadirBPM} bpm`);
          if (nadirClock !== null) parts.push(nadirClock);
          rows.push(tipRow("#38bdf8", "HR Nadir", parts.join(" · ")));
        }
        return (
          tipHead(date) +
          (rows.length ? rows.join("") : tipRow("", "Recovery", "No data")) +
          tipHint("Click to inspect night")
        );
      };

    case "sleep-stages":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const date = list[0]?.axisValue || list[0]?.name || "";
        let total = 0;
        const items = [];
        for (const p of list) {
          if (!p) continue;
          const v = Number(yScalar(p));
          if (!Number.isFinite(v)) continue;
          total += v;
          items.push({ color: p.color, name: p.seriesName, hours: v });
        }
        const rows = items.map((it) => {
          const pct = total > 0 ? Math.round((it.hours / total) * 100) : 0;
          return tipRow(it.color, it.name, `${formatDurMin(it.hours * 60)} (${pct}%)`);
        });
        return (
          tipHead(date, total > 0 ? formatDurMin(total * 60) : "") +
          (rows.length ? rows.join("") : tipRow("", "Stages", "No data")) +
          tipHint("Click to inspect night")
        );
      };

    case "sleep-scatter":
      return (params) => {
        const p = Array.isArray(params) ? params[0] : params;
        const val = rawVal(p);
        if (!Array.isArray(val) || val.length < 2) return "";
        const offset = Number(val[0]);
        const hrvZ = Number(val[1]);
        const date = val[2] || p.name || "";
        const offsetText =
          offset > 0
            ? `+${Math.round(offset)} min later`
            : offset < 0
              ? `${Math.round(offset)} min earlier`
              : "0 min (median)";
        return (
          tipHead(date) +
          tipRow("#818cf8", "Bedtime offset", offsetText) +
          tipRow("#34d399", "HRV Z-score", `${fmtSigned(hrvZ, 2)} SD`)
        );
      };

    case "corr-heatmap":
      return (params) => {
        const p = Array.isArray(params) ? params[0] : params;
        const val = rawVal(p);
        if (!Array.isArray(val) || val.length < 5) return "";
        const [lagIdx, rowIdx, rho, n, pVal] = val;
        const xData = Array.isArray(opt.xAxis) ? opt.xAxis[0]?.data : opt.xAxis?.data;
        const yData = Array.isArray(opt.yAxis) ? opt.yAxis[0]?.data : opt.yAxis?.data;
        const driver = (yData && yData[rowIdx]) || p.name || "Driver";
        const lagLabel = (xData && xData[lagIdx]) || `T+${lagIdx}`;
        const outcome =
          meta?.outcomeLabel ||
          document.querySelector(".page-head .segmented a.active")?.textContent?.trim() ||
          "Outcome";
        const rhoNum = Number(rho);
        const pNum = Number(pVal);
        return (
          tipHead(`${driver} → ${outcome}`) +
          tipRow("#38bdf8", "Lag", lagLabel) +
          tipRow(rhoNum >= 0 ? "#34d399" : "#fb7185", "Spearman ρ", fmtSigned(rhoNum, 2)) +
          tipRow("", "p-value", Number.isFinite(pNum) ? pNum.toFixed(3) : "—") +
          tipRow("", "Sample count", `n = ${n ?? "—"}`) +
          tipHint("Click to view scatter plot")
        );
      };

    case "corr-scatter":
      return (params) => {
        const p = Array.isArray(params) ? params[0] : params;
        if (!p) return "";
        if (p.seriesType === "line" || /ols|fit|trend/i.test(p.seriesName || "")) {
          return tipHead("OLS Trend Line") + tipRow("#fbbf24", "Fit", "Linear regression");
        }
        const val = rawVal(p);
        if (!Array.isArray(val) || val.length < 2) return "";
        const xAx = Array.isArray(opt.xAxis) ? opt.xAxis[0] : opt.xAxis;
        const yAx = Array.isArray(opt.yAxis) ? opt.yAxis[0] : opt.yAxis;
        const driverLabel = meta?.driverLabel || xAx?.name || "Driver";
        const driverUnit = meta?.driverUnit ? ` ${meta.driverUnit}` : "";
        const outcomeLabel = meta?.outcomeLabel || yAx?.name || "Outcome";
        const outcomeUnit = meta?.outcomeUnit ? ` ${meta.outcomeUnit}` : "";
        const header = val[2] && val[3] ? `${val[2]} → ${val[3]}` : val[2] || p.name || "Observation";
        return (
          tipHead(header) +
          tipRow("#38bdf8", driverLabel, `${val[0]}${driverUnit}`) +
          tipRow("#34d399", outcomeLabel, `${val[1]}${outcomeUnit}`)
        );
      };

    case "night":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const firstVal = rawVal(list[0]);
        const ms = Array.isArray(firstVal) ? firstVal[0] : list[0]?.axisValue;
        const rows = [];
        for (const p of list) {
          const v = yScalar(p);
          if (isMissing(v)) continue;
          const name = p.seriesName || "";
          const unit = /hrv/i.test(name) ? " ms" : /hr/i.test(name) ? " bpm" : "";
          rows.push(tipRow(p.color, name, `${v}${unit}`));
        }
        return tipHead(formatUTCTime(ms)) + (rows.length ? rows.join("") : tipRow("", "Telemetry", "No data"));
      };

    case "activity-calendar":
      return (params) => {
        const p = Array.isArray(params) ? params[0] : params;
        const val = rawVal(p);
        const date = Array.isArray(val) ? val[0] : p?.name || "";
        const trimp = Number(Array.isArray(val) ? val[1] : val);
        if (!Number.isFinite(trimp)) return tipHead(date) + tipRow("", "TRIMP", "Rest day");
        const level = trimp >= 170 ? "Peak" : trimp >= 100 ? "Hard" : trimp >= 40 ? "Moderate" : "Light";
        return tipHead(date) + tipRow(p.color || "#38bdf8", "TRIMP Load", `${trimp} (${level})`);
      };

    case "weekly-zones":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const week = list[0]?.axisValue || list[0]?.name || "";
        let totalMin = 0;
        const zoneRows = [];
        let elevRow = "";
        for (const p of list) {
          const v = Number(yScalar(p));
          if (!Number.isFinite(v)) continue;
          if (/elev/i.test(p.seriesName || "")) {
            elevRow = tipRow(p.color, "Elevation gain", `${v} m`);
          } else {
            totalMin += v;
            if (v > 0) zoneRows.push(tipRow(p.color, p.seriesName, `${v} min`));
          }
        }
        return (
          tipHead(`Week of ${week}`, `${Math.round(totalMin)} min`) +
          (zoneRows.length ? zoneRows.join("") : tipRow("", "Zone time", "0 min")) +
          elevRow
        );
      };

    case "activity-telemetry":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const elapsed = list[0]?.axisValue || list[0]?.name || "";
        const rows = [];
        for (const p of list) {
          const v = yScalar(p);
          if (isMissing(v)) continue;
          const name = p.seriesName || "";
          let unit = "";
          if (/heart|hr/i.test(name)) unit = " bpm";
          else if (/elev|alt/i.test(name)) unit = " m";
          else if (/speed/i.test(name) && !/km\/h/i.test(name)) unit = " km/h";
          else if (/speed/i.test(name)) unit = " km/h";
          rows.push(tipRow(p.color, name, `${v}${unit}`));
        }
        return tipHead(`Elapsed ${elapsed}`) + (rows.length ? rows.join("") : tipRow("", "Stream", "No data"));
      };

    case "weekly-rhythm":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const day = list[0]?.axisValue || list[0]?.name || "";
        const rows = [];
        for (const p of list) {
          const v = yScalar(p);
          if (isMissing(v)) continue;
          const name = p.seriesName || "";
          let unit = "";
          if (/hrv/i.test(name)) unit = " ms";
          else if (/rhr|resting/i.test(name)) unit = " bpm";
          else if (/stress/i.test(name)) unit = " stress";
          rows.push(tipRow(p.color, name, `${v}${unit}`));
        }
        return tipHead(day) + (rows.length ? rows.join("") : tipRow("", "Rhythm", "No data"));
      };

    case "sport-recovery":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const sport = list[0]?.axisValue || list[0]?.name || "";
        const rows = [];
        for (const p of list) {
          const v = Number(yScalar(p));
          if (!Number.isFinite(v)) continue;
          rows.push(tipRow(p.color, p.seriesName, `${fmtSigned(v, 1)} ms`));
        }
        return tipHead(sport) + (rows.length ? rows.join("") : tipRow("", "Delta", "No data"));
      };

    case "chronic-lag":
      return (params) => {
        const list = Array.isArray(params) ? params : [params];
        const win = list[0]?.axisValue || list[0]?.name || "";
        const rows = [];
        for (const p of list) {
          const v = Number(yScalar(p));
          if (!Number.isFinite(v)) continue;
          rows.push(tipRow(p.color, p.seriesName, `ρ = ${fmtSigned(v, 2)}`));
        }
        return tipHead(win) + (rows.length ? rows.join("") : tipRow("", "Correlation", "No data"));
      };

    default:
      return null;
  }
}

function styleAxisList(axisOrList, p) {
  if (!axisOrList) return;
  const list = Array.isArray(axisOrList) ? axisOrList : [axisOrList];
  for (const ax of list) {
    if (!ax || typeof ax !== "object") continue;
    ax.axisLabel = Object.assign({}, ax.axisLabel || {}, { color: p.muted });
    ax.axisLine = Object.assign({}, ax.axisLine || {}, {
      lineStyle: Object.assign({}, ax.axisLine?.lineStyle || {}, { color: p.border })
    });
    ax.axisTick = Object.assign({}, ax.axisTick || {}, {
      lineStyle: Object.assign({}, ax.axisTick?.lineStyle || {}, { color: p.border })
    });
    ax.splitLine = Object.assign({}, ax.splitLine || {}, {
      lineStyle: Object.assign({}, ax.splitLine?.lineStyle || {}, { color: p.split })
    });
    ax.nameTextStyle = Object.assign({}, ax.nameTextStyle || {}, { color: p.muted });
  }
}

function applyDefaults(opt, chartType, meta) {
  const p = palette();
  opt.backgroundColor = "transparent";
  opt.textStyle = Object.assign({ color: p.text, fontFamily: p.mono }, opt.textStyle || {});

  if (opt.legend) {
    const legends = Array.isArray(opt.legend) ? opt.legend : [opt.legend];
    for (const lg of legends) {
      if (lg && typeof lg === "object") {
        lg.textStyle = Object.assign({}, lg.textStyle || {}, { color: p.muted });
      }
    }
  }

  styleAxisList(opt.xAxis, p);
  styleAxisList(opt.yAxis, p);

  if (opt.dataZoom) {
    const zooms = Array.isArray(opt.dataZoom) ? opt.dataZoom : [opt.dataZoom];
    for (const dz of zooms) {
      if (dz && dz.type === "slider") {
        dz.borderColor = p.border;
        dz.fillerColor = p.light ? "rgba(2, 132, 199, 0.12)" : "rgba(56, 189, 248, 0.14)";
        dz.textStyle = Object.assign({}, dz.textStyle || {}, { color: p.muted });
        dz.handleStyle = Object.assign({}, dz.handleStyle || {}, {
          color: p.surface,
          borderColor: p.border
        });
      }
    }
  }

  if (opt.visualMap) {
    const vms = Array.isArray(opt.visualMap) ? opt.visualMap : [opt.visualMap];
    for (const vm of vms) {
      if (vm && typeof vm === "object") {
        vm.textStyle = Object.assign({}, vm.textStyle || {}, { color: p.muted });
      }
    }
  }

  if (opt.calendar) {
    const cals = Array.isArray(opt.calendar) ? opt.calendar : [opt.calendar];
    for (const cal of cals) {
      if (!cal || typeof cal !== "object") continue;
      cal.itemStyle = Object.assign({}, cal.itemStyle || {}, { color: p.calEmpty });
      cal.dayLabel = Object.assign({}, cal.dayLabel || {}, { color: p.muted });
      cal.monthLabel = Object.assign({}, cal.monthLabel || {}, { color: p.muted });
      cal.yearLabel = Object.assign({}, cal.yearLabel || {}, { color: p.muted });
    }
  }

  if (chartType === "sleep-ribbon" && opt.yAxis && !Array.isArray(opt.yAxis)) {
    opt.yAxis.axisLabel = Object.assign({}, opt.yAxis.axisLabel || {}, {
      formatter: (val) => formatOffset1800(val)
    });
  }

  if (chartType === "overnight-recovery" && opt.yAxis) {
    const yAxes = Array.isArray(opt.yAxis) ? opt.yAxis : [opt.yAxis];
    yAxes.forEach((ax, idx) => {
      if (!ax || typeof ax !== "object") return;
      const name = ax.name || "";
      const isClockAxis =
        ax.min === 120 ||
        ax.max === 1080 ||
        /nadir|clock|time/i.test(name) ||
        (yAxes.length >= 2 && idx === yAxes.length - 1 && !/bpm|ms|hrv|slope/i.test(name));
      if (isClockAxis) {
        ax.axisLabel = Object.assign({}, ax.axisLabel || {}, {
          formatter: (val) => formatOffset1800(val)
        });
      }
    });
  }

  if (chartType === "night") {
    opt.useUTC = true;
    const xAxes = Array.isArray(opt.xAxis) ? opt.xAxis : opt.xAxis ? [opt.xAxis] : [];
    for (const ax of xAxes) {
      if (ax && ax.type === "time") {
        ax.axisLabel = Object.assign({}, ax.axisLabel || {}, {
          formatter: (val) => formatUTCTime(val)
        });
      }
    }
  }

  if (chartType === "corr-heatmap") {
    const vm = Array.isArray(opt.visualMap) ? opt.visualMap[0] : opt.visualMap;
    if (vm && vm.inRange) {
      vm.inRange.color = p.light
        ? ["#fb7185", "#f1f5f9", "#34d399"]
        : ["#fb7185", "#1e293b", "#34d399"];
    }
    const seriesList = Array.isArray(opt.series) ? opt.series : opt.series ? [opt.series] : [];
    for (const s of seriesList) {
      if (s && s.type === "heatmap") {
        s.label = Object.assign({}, s.label || {}, {
          color: p.light ? "#0f172a" : "#f8fafc"
        });
      }
    }
  }

  if (chartType === "activity-calendar") {
    const vm = Array.isArray(opt.visualMap) ? opt.visualMap[0] : opt.visualMap;
    if (vm && vm.inRange) {
      vm.inRange.color = p.light
        ? ["#e2e8f0", "#0284c7", "#059669", "#d97706"]
        : ["#1e293b", "#0ea5e9", "#34d399", "#fbbf24"];
    }
  }

  const formatter = buildTooltipFormatter(chartType, opt, meta);
  opt.tooltip = Object.assign({}, opt.tooltip || {}, {
    confine: true,
    backgroundColor: p.tooltipBg,
    borderColor: p.border,
    borderWidth: 1,
    padding: [10, 12],
    textStyle: { color: p.text, fontSize: 12, fontFamily: p.sans },
    extraCssText: `backdrop-filter: blur(8px); -webkit-backdrop-filter: blur(8px); box-shadow: ${p.tooltipShadow}; border-radius: 8px;`
  });
  if (formatter && typeof opt.tooltip.formatter !== "function") {
    opt.tooltip.formatter = formatter;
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

    const chartType = raw._chartType || inferChartType(url);
    const meta = raw._meta || null;
    const cellMeta = raw._cellMeta || null;
    delete raw._chartType;
    delete raw._meta;
    delete raw._cellMeta;

    chart.setOption(applyDefaults(raw, chartType, meta), true);

    if (el.dataset.chartGroup) {
      chart.group = el.dataset.chartGroup;
      window.echarts.connect(el.dataset.chartGroup);
    }

    if ((el.dataset.corrHeatmap === "true" || chartType === "corr-heatmap") && cellMeta) {
      el.style.cursor = "pointer";
      chart.on("click", (params) => {
        if (!Array.isArray(params.data)) return;
        const [colIdx, rowIdx] = params.data;
        const cell = cellMeta.find((m) => m.col === colIdx && m.row === rowIdx);
        if (!cell || !window.htmx) return;
        const target = document.getElementById("corr-drilldown");
        if (target) {
          window.htmx.ajax("GET", cell.drillUrl, { target: "#corr-drilldown", swap: "innerHTML" });
        }
      });
    }

    if (SLEEP_CLICK_TYPES.has(chartType)) {
      el.style.cursor = "pointer";
      chart.on("click", (params) => {
        const dateStr = typeof params?.name === "string" ? params.name : "";
        if (/^\d{4}-\d{2}-\d{2}$/.test(dateStr)) {
          window.location.assign(`/sleep/${encodeURIComponent(dateStr)}`);
        }
      });
    }

    if (el.dataset.telemetryChart === "true" || chartType === "activity-telemetry") {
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
  if (!trackURL) return;

  if (el.dataset.mounted === "1") {
    if (el.__moveTrailMarker) {
      window.__moveTrailMarker = el.__moveTrailMarker;
    }
    return;
  }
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
        id: "route-casing",
        type: "line",
        source: "route",
        layout: { "line-cap": "round", "line-join": "round" },
        paint: { "line-color": "#090d14", "line-width": 7, "line-opacity": 0.85 }
      });
      map.addLayer({
        id: "route-line",
        type: "line",
        source: "route",
        layout: { "line-cap": "round", "line-join": "round" },
        paint: { "line-color": "#38bdf8", "line-width": 4, "line-opacity": 0.95 }
      });

      map.addSource("endpoints", {
        type: "geojson",
        data: {
          type: "FeatureCollection",
          features: [
            {
              type: "Feature",
              properties: { role: "start" },
              geometry: { type: "Point", coordinates: coords[0] }
            },
            {
              type: "Feature",
              properties: { role: "end" },
              geometry: { type: "Point", coordinates: coords[coords.length - 1] }
            }
          ]
        }
      });
      map.addLayer({
        id: "endpoint-markers",
        type: "circle",
        source: "endpoints",
        paint: {
          "circle-radius": 6,
          "circle-color": ["match", ["get", "role"], "start", "#10b981", "#f59e0b"],
          "circle-stroke-width": 2,
          "circle-stroke-color": "#ffffff"
        }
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

    const moveMarker = (idx) => {
      const src = map.getSource("cursor");
      if (src && coords[idx]) {
        src.setData({ type: "Point", coordinates: coords[idx] });
      }
    };
    el.__moveTrailMarker = moveMarker;
    window.__moveTrailMarker = moveMarker;
  } catch (err) {
    console.error("map mount failed", err);
  }
}

function hydrateAll(root = document) {
  if (root === document || root.querySelector("[data-track-url]")) {
    window.__moveTrailMarker = null;
  }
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
  applySavedTheme();
  if (themeBound) return;
  themeBound = true;
  document.addEventListener("click", (e) => {
    const btn = e.target.closest("[data-toggle-theme]");
    if (!btn) return;
    const next = themeName() === "light" ? "dark" : "light";
    document.documentElement.dataset.theme = next;
    try {
      localStorage.setItem(THEME_KEY, next);
    } catch {
      // Ignore storage access errors.
    }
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
