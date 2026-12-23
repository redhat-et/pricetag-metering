package dashboard

import (
	"bytes"
	"embed"
)

//go:embed account-services.js
var accountServices []byte

func ServiceNavigation(data []byte, enabled bool) []byte {
	if !enabled {
		return data
	}
	data = bytes.Replace(data, []byte("</nav>"), []byte(`<a href="/service-accounts">Service accounts</a></nav>`), 1)
	// The usage header inherits space-between. When the controls wrap,
	// keep navigation beside the logo and let .ab-right own the free space.
	data = bytes.Replace(data, []byte("</head>"), []byte(`<style>
header.appbar{justify-content:flex-start}
@media(min-width:1201px){
 header.appbar nav a,header.appbar nav button{padding-inline:9px}
 header.appbar .ab-right{gap:6px;justify-content:flex-end}
 header.appbar .ab-btn,header.appbar .ab-out{padding-inline:9px}
}
</style></head>`), 1)
	const createKey = `<button class="btn btn-primary" id="create-btn">+ Create key</button>`
	account := bytes.Contains(data, []byte(createKey))
	data = bytes.Replace(data, []byte(createKey), []byte(`<div style="display:flex;flex-wrap:wrap;gap:10px">
<button type="button" class="btn" style="color:var(--blu);background:#04121f;box-shadow:inset 0 0 0 1px var(--blu)" onclick="location.href='/service-accounts?create=personal'">+ Create service account</button>
`+createKey+`</div>`), 1)
	if account {
		// Install the feature inside the account shell's existing render scope.
		return bytes.Replace(data, []byte("/* ---------------- boot ---------------- */"), accountServices, 1)
	}
	for _, anchor := range []string{`<div class="kpis">`, `<div class="kpi-row">`} {
		if bytes.Contains(data, []byte(anchor)) {
			return bytes.Replace(data, []byte(anchor), []byte(`<a href="/service-accounts" id="service-spend" style="display:none;border:1px solid #303b4e;border-radius:10px;background:#141820;padding:14px 18px;margin:12px 0;color:#98cfff">Service account spend · this month <b></b> →</a>
<script>
(async function(){
 const tile=document.getElementById('service-spend');
 try{
  const r=await fetch('/api/v1/service-accounts/dashboard',{cache:'no-store',redirect:'error'});
  if(!r.ok)return;
  const data=await r.json();if(!data.visible)return;
  const accounts=(data.accounts||[]).filter(a=>a.usage&&(location.pathname!=='/account'||a.mine));
  const total=accounts.flatMap(a=>a.usage).reduce((n,x)=>n+x.spend,0);
  tile.querySelector('b').textContent=total.toLocaleString('en-US',{style:'currency',currency:'USD'})+' · '+accounts.length+' accounts';
  tile.style.display='block';
 }catch{ /* The management link stays available. */ }
})();
</script>`+anchor), 1)
		}
	}
	return data
}

//go:embed service-accounts.html
var ServicePage []byte

//go:embed dashboard.html manager.html admin.html routing.html login.html user-dashboard.html welcome.html coming-soon.html account.html blocked.html onboarding.html terms.html management-admin-*.html management-*.js
var FS embed.FS
