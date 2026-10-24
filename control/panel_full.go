//go:build full

package control

import (
	"io"
	"net/http"
)

// panelHTML is a single page that talks to the endpoints this server already
// exposes. It loads nothing from anywhere else: an operations network often has no
// route to a CDN, and a dashboard whose styling silently fails is worse than one
// written in plain HTML.
const panelHTML = `<!DOCTYPE html>
<html lang="zh">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>nak</title>
<style>
:root{color-scheme:dark}
body{font:14px ui-monospace,SFMono-Regular,Menlo,monospace;background:#0d1117;color:#c9d1d9;margin:0;padding:24px}
h1{font-size:15px;font-weight:600;margin:0 0 2px;letter-spacing:.02em}
.sub{color:#8b949e;font-size:12px;margin-bottom:18px}
table{border-collapse:collapse;width:100%;margin-bottom:16px}
th,td{text-align:left;padding:6px 10px;border-bottom:1px solid #21262d;font-size:13px;white-space:nowrap}
th{color:#8b949e;font-weight:500;font-size:11px;text-transform:uppercase;letter-spacing:.06em}
tbody tr:hover td{background:#161b22}
.ok{color:#3fb950}
.bad{color:#f85149}
.muted{color:#8b949e}
.stats{display:flex;gap:24px;flex-wrap:wrap;color:#8b949e;font-size:12px}
.stats b{color:#c9d1d9;font-weight:500}
#err{color:#f85149;font-size:12px;min-height:16px;margin-top:8px}
</style>
</head>
<body>
<h1>nak</h1>
<div class="sub" id="sub">连接中…</div>
<div class="stats" id="stats"></div>
<table>
<thead><tr><th>region</th><th>当前节点</th><th>成员</th><th>状态</th><th>类型</th></tr></thead>
<tbody id="rows"><tr><td colspan="5" class="muted">载入中…</td></tr></tbody>
</table>
<div id="err"></div>
<script>
var REFRESH_MS = 3000;

function text(value) {
  var td = document.createElement('td');
  td.textContent = value;
  return td;
}

function render(payload) {
  var groups = payload.proxies || {};
  var names = Object.keys(groups).filter(function (name) { return name !== 'DIRECT'; }).sort();
  var rows = document.getElementById('rows');
  rows.textContent = '';

  if (names.length === 0) {
    var empty = document.createElement('tr');
    var cell = text('没有 region');
    cell.className = 'muted';
    cell.colSpan = 5;
    empty.appendChild(cell);
    rows.appendChild(empty);
    return;
  }

  names.forEach(function (name) {
    var group = groups[name];
    var tr = document.createElement('tr');
    tr.appendChild(text(name));
    tr.appendChild(text(group.now || '—'));
    tr.appendChild(text(String((group.all || []).length)));
    var state = document.createElement('span');
    state.textContent = group.alive ? '健康' : '不可用';
    state.className = group.alive ? 'ok' : 'bad';
    var stateCell = document.createElement('td');
    stateCell.appendChild(state);
    tr.appendChild(stateCell);
    tr.appendChild(text(group.type || '—'));
    rows.appendChild(tr);
  });
}

async function refresh() {
  try {
    var proxies = await fetch('/proxies', { cache: 'no-store' });
    render(await proxies.json());

    var memory = await (await fetch('/memory', { cache: 'no-store' })).json();
    var traffic = await (await fetch('/traffic', { cache: 'no-store' })).json();

    document.getElementById('sub').textContent = '每 ' + (REFRESH_MS / 1000) + ' 秒刷新';
    document.getElementById('stats').innerHTML = '';
    [
      ['上行', traffic.up],
      ['下行', traffic.down],
      ['内存', memory.heap_in_use || memory.rss || '—']
    ].forEach(function (pair) {
      var span = document.createElement('span');
      var label = document.createElement('b');
      label.textContent = String(pair[1]);
      span.textContent = pair[0] + ' ';
      span.appendChild(label);
      document.getElementById('stats').appendChild(span);
    });
    document.getElementById('err').textContent = '';
  } catch (error) {
    document.getElementById('err').textContent = '刷新失败：' + error;
  }
}

refresh();
setInterval(refresh, REFRESH_MS);
</script>
</body>
</html>
`

// handlePanel serves the dashboard. Reads only: every write endpoint still needs the
// bearer secret, and putting a secret in page source would hand it to anyone who can
// reach this port.
func (s *Server) handlePanel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, panelHTML)
}
