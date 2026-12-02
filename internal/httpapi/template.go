// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package httpapi

import "html/template"

// dashboardTemplate is the single server-rendered page. Styling and the
// polling script are inline so the dashboard has no external dependencies.
func dashboardTemplate() *template.Template {
	return template.Must(template.New("dashboard").Parse(pageHTML))
}

const pageHTML = `{{define "css"}}
:root{--bg:#101214;--panel:#171a1e;--panel2:#1d2126;--ink:#e8e6e0;--muted:#8a9096;--line:#2a3037;--accent:#d9a441;--teal:#4fa8a0;--danger:#d2695a;--mono:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
*{box-sizing:border-box}
html,body{margin:0;background:var(--bg);color:var(--ink);font:15px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
a{color:var(--teal)}
h1,h2,h3{font-family:Georgia,"Iowan Old Style","Times New Roman",serif;font-weight:400;letter-spacing:.01em;margin:0}
h1{font-size:28px}
h2{font-size:17px;color:var(--muted);text-transform:uppercase;letter-spacing:.12em;font-family:system-ui,sans-serif;font-size:12px;margin-bottom:10px}
h3{font-size:14px;margin:10px 0 6px;font-family:var(--mono)}
code,textarea,input{font-family:var(--mono);font-size:13px}
.wrap{max-width:1240px;margin:0 auto;padding:0 24px 48px}
.masthead{display:flex;flex-wrap:wrap;justify-content:space-between;align-items:flex-end;gap:20px;padding:36px 0 20px;border-bottom:1px solid var(--line)}
.tagline{color:var(--muted);margin:6px 0 0;max-width:560px}
.statline{display:flex;gap:28px;margin:0}
.statline div{min-width:80px}
.statline dt{color:var(--muted);font-size:11px;text-transform:uppercase;letter-spacing:.1em}
.statline dd{margin:2px 0 0;font-family:var(--mono);font-size:18px}
.statline dd.offline{color:var(--danger)}
.querybar{background:var(--panel);border:1px solid var(--line);border-radius:6px;padding:14px 16px;margin:24px 0 20px}
.querybar label{color:var(--muted);font-size:12px;text-transform:uppercase;letter-spacing:.1em;display:block;margin-bottom:6px}
textarea{width:100%;background:var(--bg);color:var(--ink);border:1px solid var(--line);border-radius:4px;padding:10px 12px;resize:vertical;min-height:56px}
textarea:focus,input:focus{outline:none;border-color:var(--accent)}
.controls{display:flex;flex-wrap:wrap;gap:14px;align-items:flex-end;margin-top:12px}
.controls label{margin:0}
.controls input{display:block;margin-top:4px;background:var(--bg);color:var(--ink);border:1px solid var(--line);border-radius:4px;padding:7px 10px;width:150px}
button{background:var(--accent);color:#141414;border:0;border-radius:4px;padding:9px 16px;font:600 13px system-ui,sans-serif;cursor:pointer}
button.chip{background:var(--panel2);color:var(--ink);border:1px solid var(--line);padding:4px 8px;font:12px var(--mono);margin:2px 2px 0 0}
button.chip:hover{border-color:var(--teal)}
.ranges{color:var(--muted);font-size:13px;margin-left:auto}
.layout{display:grid;grid-template-columns:minmax(0,2.2fr) minmax(260px,1fr);gap:20px}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:6px;padding:16px}
.chart{width:100%;height:auto;display:block}
.grid{stroke:var(--line);stroke-width:1}
.axis{fill:var(--muted);font:11px var(--mono)}
.legend{display:flex;flex-direction:column;gap:6px;margin-top:14px;max-height:220px;overflow:auto}
.legend-item{display:flex;align-items:center;gap:10px;font:12px var(--mono)}
.legend-item i{width:18px;height:3px;display:inline-block;flex:none}
.legend-name{flex:1;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.legend-val{color:var(--muted)}
table.results{width:100%;border-collapse:collapse;margin-top:18px;font-size:13px}
table.results th,table.results td{padding:8px 10px;border-bottom:1px solid var(--line);text-align:left;white-space:nowrap}
table.results th{color:var(--muted);font-weight:500;text-transform:uppercase;font-size:11px;letter-spacing:.08em}
table.results td.num,table.results th.num{text-align:right;font-family:var(--mono)}
table.results td code{max-width:420px;overflow:hidden;text-overflow:ellipsis;display:inline-block;vertical-align:bottom}
.error{background:#2a1c1a;border:1px solid var(--danger);color:#f1c7bf;border-radius:6px;padding:14px 16px;font-family:var(--mono);font-size:13px;white-space:pre-wrap}
.empty{border:1px dashed var(--line);border-radius:6px;padding:28px;color:var(--muted);text-align:center}
.kv{display:grid;grid-template-columns:1fr auto;gap:6px 12px;margin:0;font-size:13px}
.kv dt{color:var(--muted)}
.kv dd{margin:0;font-family:var(--mono);text-align:right}
.hint{color:var(--muted);font-size:13px;margin-top:14px}
footer{color:var(--muted);font-size:12px;margin-top:32px;display:flex;justify-content:space-between;flex-wrap:wrap;gap:10px}
@media (max-width:900px){.layout{grid-template-columns:1fr}.statline{gap:16px}.statline div{min-width:64px}.statline dd{font-size:15px}.ranges{margin-left:0;width:100%}}
{{end}}
{{define "chart"}}
{{if .Error}}<div class="error" role="alert"><strong>Query failed.</strong> {{.Error}}</div>
{{else if not .HasData}}<div class="empty">No samples in this range. Check the selector and time range, or ingest data with <code>chronodb ingest</code>.</div>
{{else}}<div>{{.Chart}}</div>
<div class="legend">{{range .Legend}}<span class="legend-item"><i style="background:{{.Color}}"></i><span class="legend-name">{{.Name}}</span><span class="legend-val">{{.Last}}</span></span>{{end}}</div>{{end}}
{{end}}
{{define "table"}}
{{if and (not .Error) .Table}}<table class="results"><thead><tr><th>Series</th><th class="num">Last</th><th class="num">Min</th><th class="num">Max</th><th class="num">Mean</th><th class="num">Points</th></tr></thead>
<tbody>{{range .Table}}<tr><td><code>{{.Name}}</code></td><td class="num">{{.Last}}</td><td class="num">{{.Min}}</td><td class="num">{{.Max}}</td><td class="num">{{.Mean}}</td><td class="num">{{.Points}}</td></tr>{{end}}</tbody></table>{{end}}
{{end}}
{{define "chartRegion"}}<div id="chart-region">{{template "chart" .}}{{template "table" .}}</div>{{end}}
{{define "page"}}<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>chronodb</title><style>{{template "css" .}}</style></head>
<body><div class="wrap">
<header class="masthead">
<div><h1>chronodb</h1><p class="tagline">Columnar time series with Gorilla compression, an inverted label index and a PromQL subset.</p></div>
<dl class="statline">
<div><dt>Series</dt><dd id="stat-series">{{index .Stats "Series"}}</dd></div>
<div><dt>Samples</dt><dd id="stat-samples">{{index .Stats "SamplesIn"}}</dd></div>
<div><dt>Ingest / s</dt><dd id="stat-rate">{{index .Stats "Rate"}}</dd></div>
<div><dt>Blocks</dt><dd id="stat-blocks">{{index .Stats "Blocks"}}</dd></div>
<div><dt>Status</dt><dd id="stat-state" class="live">live</dd></div>
</dl>
</header>
<section class="querybar">
<form id="qform" method="get" action="/">
<label for="query">PromQL query</label>
<textarea id="query" name="query" rows="2" spellcheck="false" placeholder="rate(http_requests_total{job=&quot;api&quot;}[5m])">{{.Query}}</textarea>
<div class="controls">
<label>Start<input id="start" name="start" value="{{.Start}}"></label>
<label>End<input id="end" name="end" value="{{.End}}"></label>
<label>Step<input id="step" name="step" value="{{.Step}}"></label>
<button type="submit">Run query</button>
<span class="ranges">Quick range:
{{range $r := .Quick}}<a href="#" data-range="{{$r}}">{{$r}}</a> {{end}}</span>
</div>
</form>
</section>
<div class="layout">
<section class="panel">{{template "chartRegion" .}}
{{if not .HasQuery}}<p class="hint">Examples: <code>http_requests_total</code>, <code>rate(http_requests_total[5m])</code>, <code>sum by (job) (rate(http_requests_total[5m]))</code>, <code>topk(3, http_requests_total)</code>. Click a label value on the right to add a matcher.</p>{{end}}
</section>
<aside class="panel">
<h2>Label browser</h2>
{{if not .Labels}}<p class="hint">No series yet.</p>{{end}}
{{range $g := .Labels}}<h3>{{$g.Name}}</h3><div>{{range $v := $g.Values}}<button type="button" class="chip" data-name="{{$g.Name}}" data-value="{{$v}}">{{$g.Name}}="{{$v}}"</button>{{end}}</div>{{end}}
<h2 style="margin-top:22px">Ingest and storage</h2>
<dl class="kv">
<dt>Deduplicated samples</dt><dd id="side-deduped">{{index .Stats "Deduped"}}</dd>
<dt>Out of order</dt><dd id="side-ooo">{{index .Stats "OutOfOrder"}}</dd>
<dt>Rejected</dt><dd id="side-rejected">{{index .Stats "Rejected"}}</dd>
<dt>WAL bytes</dt><dd id="side-wal">{{index .Stats "WALBytes"}}</dd>
<dt>Block bytes</dt><dd id="side-block">{{index .Stats "BlockBytes"}}</dd>
<dt>Blocks written</dt><dd id="side-written">{{index .Stats "BlocksTotal"}}</dd>
<dt>Retention</dt><dd>{{.Retention}}</dd>
<dt>Query cache hits</dt><dd id="side-hits">{{index .Stats "CacheHits"}}</dd>
<dt>Uptime</dt><dd id="side-uptime">{{index .Stats "Uptime"}}</dd>
</dl>
</aside>
</div>
<footer><span>chronodb {{.Version}}</span><span>API reference: docs/HTTP-API.md. Endpoints: /api/v1/query, /api/v1/query_range, /api/v1/write, /metrics.</span></footer>
</div>
<script>
(function () {
  var form = document.getElementById('qform');
  function setText(id, v) { var el = document.getElementById(id); if (el) el.textContent = v; }
  function setStatus(s) { var el = document.getElementById('stat-state'); if (!el) return; el.textContent = s; el.className = s; }
  function fmt(v) { if (typeof v !== 'number') return v; return v >= 1000 ? Math.round(v).toLocaleString('en-US') : Math.round(v * 10) / 10; }
  function refreshStatus() {
    fetch('/api/v1/status', { cache: 'no-store' }).then(function (r) { return r.json(); }).then(function (j) {
      var d = j.data || {};
      setText('stat-series', fmt(d.series)); setText('stat-samples', fmt(d.samplesIn)); setText('stat-rate', fmt(d.samplesPerSec)); setText('stat-blocks', fmt(d.blocks));
      setText('side-deduped', fmt(d.samplesDeduped)); setText('side-ooo', fmt(d.samplesOutOfOrder)); setText('side-rejected', fmt(d.samplesRejected));
      setText('side-wal', fmt(d.walBytes)); setText('side-block', fmt(d.blockBytes)); setText('side-written', fmt(d.blocksWritten));
      setText('side-hits', fmt(d.queryCacheHits)); setText('side-uptime', d.uptimeSeconds + 's');
      setStatus('live');
    }).catch(function () { setStatus('offline'); });
  }
  var current = new URLSearchParams(window.location.search);
  function refreshChart() {
    if (!current.get('query')) return;
    var p = new URLSearchParams();
    ['query', 'start', 'end', 'step'].forEach(function (k) { if (current.get(k)) p.set(k, current.get(k)); });
    fetch('/?partial=chart&' + p.toString(), { cache: 'no-store' }).then(function (r) { return r.text(); }).then(function (t) {
      var el = document.getElementById('chart-region'); if (el) el.innerHTML = t;
    }).catch(function () { });
  }
  document.querySelectorAll('[data-range]').forEach(function (a) {
    a.addEventListener('click', function (e) {
      e.preventDefault();
      document.getElementById('start').value = 'now-' + a.getAttribute('data-range');
      document.getElementById('end').value = 'now';
      form.submit();
    });
  });
  function insertMatcher(name, value) {
    var input = document.getElementById('query');
    var m = name + '="' + value + '"';
    var q = input.value;
    var open = q.indexOf('{');
    if (open < 0) { input.value = (q && !/\s$/.test(q) ? q + ' ' : q) + '{' + m + '}'; return; }
    var close = q.lastIndexOf('}');
    if (close < open) { input.value = q + m + '}'; return; }
    var inner = q.slice(open + 1, close).trim().replace(/,\s*$/, '');
    input.value = q.slice(0, open + 1) + (inner ? inner + ', ' : '') + m + q.slice(close);
  }
  document.querySelectorAll('.chip').forEach(function (b) {
    b.addEventListener('click', function () { insertMatcher(b.getAttribute('data-name'), b.getAttribute('data-value')); document.getElementById('query').focus(); });
  });
  setTimeout(refreshStatus, 300);
  setInterval(refreshStatus, 5000);
  setInterval(refreshChart, 15000);
})();
</script>
</body></html>
{{end}}`
