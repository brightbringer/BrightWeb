package browser

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ytcloud/internal/packer"
	"ytcloud/internal/sysutil"
)

// ============================================================================
// BRIGHTWEB BUILT-IN WEB BUILDER BACKEND
// Generates ultra-compact self-contained HTML+CSS+JS websites (with Zero-Trace
// Frame-0 SiteMeta and recursive BTWeb Playlist Chain widgets!), copies local
// images cleanly into assets/, and saves/loads btweb-project.json!
// ============================================================================

type BuilderBlock struct {
	ID          string              `json:"id"`
	Type        string              `json:"type"` // "hero", "heading", "text", "button", "image", "cards", "playlist", "series", "autoupdate", "divider", "html"
	Title       string              `json:"title,omitempty"`
	Subtitle    string              `json:"subtitle,omitempty"`
	Content     string              `json:"content,omitempty"`
	URL         string              `json:"url,omitempty"`
	Password    string              `json:"password,omitempty"` // Optional auto-unlock password(s) (use "||" for multi-layer!)
	Label       string              `json:"label,omitempty"`
	Style       string              `json:"style,omitempty"` // "primary", "secondary", "cards", "buttons"
	Align       string              `json:"align,omitempty"` // "left", "center", "right"
	ImagePath   string              `json:"image_path,omitempty"`
	ImageRel    string              `json:"image_rel,omitempty"` // relative path inside exported site (assets/...)
	Caption     string              `json:"caption,omitempty"`
	Items       []BuilderCardItem   `json:"items,omitempty"`
	ShowSearch  bool                `json:"show_search,omitempty"`
	ShowTabs    bool                `json:"show_tabs,omitempty"`
	ShowUnlock  bool                `json:"show_unlock,omitempty"`
	Reverse     bool                `json:"reverse,omitempty"`
}

type BuilderCardItem struct {
	Title    string `json:"title"`
	Desc     string `json:"desc"`
	URL      string `json:"url"`
	Icon     string `json:"icon"`
	Password string `json:"password,omitempty"`
}

type BuilderProject struct {
	Title    string         `json:"title"`
	Subtitle string         `json:"subtitle"`
	Icon     string         `json:"icon"`
	Category string         `json:"category"`
	Version  string         `json:"version"`
	Theme    string         `json:"theme"`  // "dark-neon", "light-clean", "retro-paper", "terminal", "gradient"
	Accent   string         `json:"accent"` // "#38bdf8"
	Blocks   []BuilderBlock `json:"blocks"`
}

func (p BuilderProject) ToSiteMetadata() *packer.SiteMetadata {
	return &packer.SiteMetadata{
		Title:    strings.TrimSpace(p.Title),
		Subtitle: strings.TrimSpace(p.Subtitle),
		Icon:     strings.TrimSpace(p.Icon),
		Category: strings.TrimSpace(p.Category),
		Version:  strings.TrimSpace(p.Version),
	}
}

func themeCSSForBuilder(theme, accent string) string {
	acc := strings.TrimSpace(accent)
	if len(acc) != 7 || acc[0] != '#' {
		acc = "#38bdf8"
	}
	switch theme {
	case "light-clean":
		return fmt.Sprintf(`:root{--bg:#f8fafc;--card:#ffffff;--border:#e2e8f0;--text:#0f172a;--muted:#475569;--acc:%s;--btn-txt:#ffffff;--font:system-ui,-apple-system,"Segoe UI",sans-serif}`, acc)
	case "retro-paper":
		return fmt.Sprintf(`:root{--bg:#f4efe6;--card:#fffdf8;--border:#d6cbb8;--text:#261f18;--muted:#6b5d4d;--acc:%s;--btn-txt:#ffffff;--font:Georgia,"Times New Roman",serif}`, acc)
	case "terminal":
		return fmt.Sprintf(`:root{--bg:#050b07;--card:#0a150e;--border:#193d24;--text:#b6ffcb;--muted:#5ea874;--acc:%s;--btn-txt:#031208;--font:"Cascadia Code",Consolas,monospace}`, acc)
	case "gradient":
		return fmt.Sprintf(`:root{--bg:linear-gradient(145deg,#110a29 0%%,#1e1145 50%%,#0b1c36 100%%);--card:rgba(255,255,255,.07);--border:rgba(255,255,255,.15);--text:#f5f3ff;--muted:#c4b5fd;--acc:%s;--btn-txt:#0b1020;--font:system-ui,-apple-system,"Segoe UI",sans-serif}`, acc)
	default: // dark-neon
		return fmt.Sprintf(`:root{--bg:#070c18;--card:#10182b;--border:#1e2c4a;--text:#e6eefc;--muted:#8fa4cc;--acc:%s;--btn-txt:#04111d;--font:system-ui,-apple-system,"Segoe UI",sans-serif}`, acc)
	}
}

// RenderBuilderHTML renders a complete, compact, responsive HTML5 page from a BuilderProject.
// When isPreview is true, local images use /api/builder/asset?path=... so they render live before export!
func RenderBuilderHTML(proj BuilderProject, isPreview bool) string {
	var b bytes.Buffer
	title := strings.TrimSpace(proj.Title)
	if title == "" {
		title = "Meu Site BrightWeb"
	}
	b.WriteString("<!DOCTYPE html>\n<html lang=\"pt-BR\">\n<head>\n<meta charset=\"UTF-8\">\n<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n<title>")
	b.WriteString(html.EscapeString(title))
	b.WriteString("</title>\n<style>\n")
	b.WriteString(themeCSSForBuilder(proj.Theme, proj.Accent))
	b.WriteString(`
*{box-sizing:border-box}
body{margin:0;min-height:100vh;background:var(--bg);color:var(--text);font-family:var(--font);line-height:1.6}
.wrap{max-width:860px;margin:0 auto;padding:28px 18px 54px}
.blk{margin:0 0 18px}
.hero{text-align:center;padding:26px 20px;background:var(--card);border:1px solid var(--border);border-radius:16px}
.hero-ico{font-size:44px;line-height:1.1;margin-bottom:8px}
.hero h1{margin:0 0 6px;font-size:28px;line-height:1.2}
.hero p{margin:0;color:var(--muted);font-size:15px}
.badge-ver{display:inline-block;margin-top:10px;padding:3px 10px;border-radius:99px;font-size:11px;border:1px solid var(--border);color:var(--muted)}
h2.hd{margin:8px 0;font-size:22px}
p.txt{margin:0;white-space:pre-wrap;font-size:15px}
.btn-row{display:flex;gap:10px;flex-wrap:wrap}
.btn{display:inline-flex;align-items:center;gap:8px;padding:11px 18px;border-radius:10px;text-decoration:none;font-weight:700;font-size:14px;cursor:pointer;border:1px solid var(--border);transition:transform .12s,opacity .12s}
.btn:hover{transform:translateY(-1px);opacity:.93}
.btn.primary{background:var(--acc);color:var(--btn-txt);border-color:transparent}
.btn.secondary{background:var(--card);color:var(--text)}
.img-box{background:var(--card);border:1px solid var(--border);border-radius:14px;overflow:hidden;text-align:center}
.img-box img{max-width:100%;height:auto;display:block;margin:0 auto}
.img-cap{padding:8px 12px;font-size:12.5px;color:var(--muted)}
.cards-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(230px,1fr));gap:12px}
.card{display:flex;flex-direction:column;gap:6px;padding:15px;background:var(--card);border:1px solid var(--border);border-radius:13px;text-decoration:none;color:var(--text);transition:border-color .15s,transform .12s}
.card:hover{border-color:var(--acc);transform:translateY(-2px)}
.card-head{display:flex;align-items:center;gap:8px;font-weight:700;font-size:15px}
.card-desc{font-size:13px;color:var(--muted)}
.card-meta{margin-top:auto;padding-top:6px;font-size:11px;color:var(--muted);display:flex;justify-content:space-between;gap:6px}
.div-line{border:none;border-top:1px solid var(--border);margin:20px 0}
.chain-box{background:var(--card);border:1px solid var(--border);border-radius:14px;padding:16px}
.chain-head{display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap;margin-bottom:10px}
.chain-title{font-weight:700;font-size:16px}
.chain-tools{display:flex;gap:8px;flex-wrap:wrap;margin-bottom:10px}
.chain-in{flex:1;min-width:150px;padding:8px 10px;border-radius:8px;border:1px solid var(--border);background:rgba(0,0,0,.18);color:var(--text);font-size:13px}
.tabs{display:flex;gap:6px;flex-wrap:wrap;margin-bottom:10px}
.tab{padding:5px 11px;border-radius:99px;border:1px solid var(--border);background:transparent;color:var(--muted);font-size:12px;cursor:pointer}
.tab.active{background:var(--acc);color:var(--btn-txt);border-color:transparent;font-weight:700}
.chain-list{display:flex;flex-direction:column;gap:8px}
.chain-btn{display:flex;align-items:center;justify-content:space-between;gap:10px;padding:11px 14px;border-radius:10px;background:rgba(255,255,255,.03);border:1px solid var(--border);color:var(--text);text-decoration:none;cursor:pointer;text-align:left}
.chain-btn:hover{border-color:var(--acc)}
.series-bar{display:flex;justify-content:space-between;align-items:center;gap:10px;flex-wrap:wrap;padding:12px 14px;background:var(--card);border:1px solid var(--border);border-radius:12px}
.update-banner{display:none;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;padding:12px 16px;border-radius:12px;background:rgba(56,189,248,.14);border:1px solid var(--acc);margin-bottom:16px}
.muted{color:var(--muted);font-size:12.5px}
</style>
</head>
<body>
<div class="wrap">
`)

	hasDynamic := false
	for bi, blk := range proj.Blocks {
		align := "left"
		if blk.Align == "center" || blk.Align == "right" {
			align = blk.Align
		}
		switch blk.Type {
		case "hero":
			b.WriteString(`<section class="blk hero">`)
			if strings.TrimSpace(blk.IconOr(proj.Icon)) != "" {
				b.WriteString(`<div class="hero-ico">`)
				b.WriteString(html.EscapeString(blk.IconOr(proj.Icon)))
				b.WriteString(`</div>`)
			}
			t := blk.Title
			if strings.TrimSpace(t) == "" {
				t = title
			}
			b.WriteString(`<h1>`)
			b.WriteString(html.EscapeString(t))
			b.WriteString(`</h1>`)
			sub := blk.Subtitle
			if strings.TrimSpace(sub) == "" {
				sub = proj.Subtitle
			}
			if strings.TrimSpace(sub) != "" {
				b.WriteString(`<p>`)
				b.WriteString(html.EscapeString(sub))
				b.WriteString(`</p>`)
			}
			if strings.TrimSpace(proj.Version) != "" || strings.TrimSpace(proj.Category) != "" {
				b.WriteString(`<span class="badge-ver">`)
				parts := []string{}
				if strings.TrimSpace(proj.Category) != "" {
					parts = append(parts, proj.Category)
				}
				if strings.TrimSpace(proj.Version) != "" {
					parts = append(parts, "v"+strings.TrimPrefix(strings.TrimSpace(proj.Version), "v"))
				}
				b.WriteString(html.EscapeString(strings.Join(parts, " · ")))
				b.WriteString(`</span>`)
			}
			b.WriteString("</section>\n")

		case "heading":
			b.WriteString(fmt.Sprintf(`<h2 class="blk hd" style="text-align:%s">%s</h2>`+"\n", align, html.EscapeString(blk.Title)))

		case "text":
			b.WriteString(fmt.Sprintf(`<p class="blk txt" style="text-align:%s">%s</p>`+"\n", align, html.EscapeString(blk.Content)))

		case "button":
			st := "primary"
			if blk.Style == "secondary" {
				st = "secondary"
			}
			just := "flex-start"
			if align == "center" {
				just = "center"
			} else if align == "right" {
				just = "flex-end"
			}
			href := strings.TrimSpace(blk.URL)
			if href == "" {
				href = "#"
			}
			lbl := blk.Label
			if strings.TrimSpace(lbl) == "" {
				lbl = "Abrir Link"
			}
			b.WriteString(fmt.Sprintf(`<div class="blk btn-row" style="justify-content:%s"><a class="btn %s" href="%s" data-btweb="1"%s>%s</a></div>`+"\n",
				just, st, html.EscapeString(href), pwAttr(blk.Password), html.EscapeString(lbl)))

		case "image":
			src := blk.ImageRel
			if isPreview && strings.TrimSpace(blk.ImagePath) != "" {
				src = "/api/builder/asset?path=" + urlQueryEscape(blk.ImagePath)
			}
			if strings.TrimSpace(src) != "" {
				b.WriteString(`<figure class="blk img-box"><img src="`)
				b.WriteString(html.EscapeString(src))
				b.WriteString(`" alt="`)
				b.WriteString(html.EscapeString(blk.Caption))
				b.WriteString(`">`)
				if strings.TrimSpace(blk.Caption) != "" {
					b.WriteString(`<figcaption class="img-cap">`)
					b.WriteString(html.EscapeString(blk.Caption))
					b.WriteString(`</figcaption>`)
				}
				b.WriteString("</figure>\n")
			}

		case "cards":
			b.WriteString(`<div class="blk cards-grid">`)
			for _, it := range blk.Items {
				href := strings.TrimSpace(it.URL)
				if href == "" {
					href = "#"
				}
				b.WriteString(`<a class="card" href="`)
				b.WriteString(html.EscapeString(href))
				b.WriteString(`" data-btweb="1"`)
				b.WriteString(pwAttr(it.Password))
				b.WriteString(`><div class="card-head">`)
				if strings.TrimSpace(it.Icon) != "" {
					b.WriteString(`<span>`)
					b.WriteString(html.EscapeString(it.Icon))
					b.WriteString(`</span>`)
				}
				b.WriteString(`<span>`)
				b.WriteString(html.EscapeString(it.Title))
				b.WriteString(`</span></div>`)
				if strings.TrimSpace(it.Desc) != "" {
					b.WriteString(`<div class="card-desc">`)
					b.WriteString(html.EscapeString(it.Desc))
					b.WriteString(`</div>`)
				}
				b.WriteString(`</a>`)
			}
			b.WriteString("</div>\n")

		case "playlist":
			hasDynamic = true
			cid := fmt.Sprintf("bt-chain-%d", bi)
			mode := "buttons"
			if blk.Style == "cards" {
				mode = "cards"
			}
			b.WriteString(fmt.Sprintf(`<section class="blk chain-box" id="%s" data-bt-playlist="%s"%s data-mode="%s" data-search="%v" data-tabs="%v" data-unlock="%v" data-reverse="%v">`,
				cid, html.EscapeString(strings.TrimSpace(blk.URL)), pwAttr(blk.Password), mode, blk.ShowSearch, blk.ShowTabs, blk.ShowUnlock, blk.Reverse))
			b.WriteString(`<div class="chain-head"><div class="chain-title">`)
			if strings.TrimSpace(blk.Title) != "" {
				b.WriteString(html.EscapeString(blk.Title))
			} else {
				b.WriteString("🔗 Cadeia Dinâmica (Zero-Trace)")
			}
			b.WriteString(`</div><span class="muted" data-chain-status>Aguardando leitura do Frame 0...</span></div>`)
			b.WriteString(`<div class="chain-tools">`)
			if blk.ShowSearch {
				b.WriteString(`<input type="text" class="chain-in" data-chain-search placeholder="🔍 Filtrar botões/títulos...">`)
			}
			if blk.ShowUnlock {
				b.WriteString(`<input type="password" class="chain-in" data-chain-pw placeholder="🔑 Senha da playlist (opcional)..." style="max-width:210px"><button type="button" class="btn secondary" data-chain-unlock style="padding:7px 12px;font-size:12px">🔓 Aplicar</button>`)
			}
			b.WriteString(`</div><div class="tabs" data-chain-tabs></div><div class="`)
			if mode == "cards" {
				b.WriteString("cards-grid")
			} else {
				b.WriteString("chain-list")
			}
			b.WriteString(`" data-chain-items></div></section>` + "\n")

		case "series":
			hasDynamic = true
			b.WriteString(fmt.Sprintf(`<nav class="blk series-bar" data-bt-series="%s"%s><span class="muted">📖 Carregando série (Frame 0)...</span></nav>`+"\n",
				html.EscapeString(strings.TrimSpace(blk.URL)), pwAttr(blk.Password)))

		case "autoupdate":
			hasDynamic = true
			b.WriteString(fmt.Sprintf(`<div class="blk update-banner" data-bt-autoupdate="%s"%s data-cur-ver="%s"></div>`+"\n",
				html.EscapeString(strings.TrimSpace(blk.URL)), pwAttr(blk.Password), html.EscapeString(strings.TrimSpace(proj.Version))))

		case "divider":
			b.WriteString("<hr class=\"blk div-line\">\n")

		case "html":
			b.WriteString(`<div class="blk">`)
			b.WriteString(blk.Content)
			b.WriteString("</div>\n")
		}
	}

	b.WriteString("</div>\n")

	if hasDynamic {
		// Ultra-compact zero-trace runtime talking strictly to window.BTWeb bridge (zero external network!)
		b.WriteString(`<script>
(function(){
  const esc = s => String(s||'').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const fmtB = b => !b ? '' : (b < 1024 ? b+' B' : b < 1048576 ? (b/1024).toFixed(1)+' KB' : (b/1048576).toFixed(2)+' MB');
  const splitPws = s => String(s||'').split('||').map(x => x.trim()).filter(Boolean);
  const mkPwAttr = pws => (pws && pws.length) ? (' data-bt-pw="'+esc(pws.join('||'))+'"') : '';
  function waitBridge(cb){
    if (window.BTWeb && typeof window.BTWeb.playlistEntries === 'function') return cb(window.BTWeb);
    setTimeout(() => waitBridge(cb), 60);
  }
  function boot(BT){
    // 1. Playlist Zero-Trace Chains
    document.querySelectorAll('[data-bt-playlist]').forEach(async (sec) => {
      const url = sec.dataset.btPlaylist;
      const mode = sec.dataset.mode || 'buttons';
      const showTabs = sec.dataset.tabs === 'true';
      const rev = sec.dataset.reverse === 'true';
      const stEl = sec.querySelector('[data-chain-status]');
      const itemsEl = sec.querySelector('[data-chain-items]');
      const tabsEl = sec.querySelector('[data-chain-tabs]');
      const searchEl = sec.querySelector('[data-chain-search]');
      const pwEl = sec.querySelector('[data-chain-pw]');
      const unlockBtn = sec.querySelector('[data-chain-unlock]');
      if (!url) { if (stEl) stEl.textContent = 'Configure a URL da playlist no Builder.'; return; }

      let records = [];
      let activeCat = 'Todos';
      let activePws = splitPws(sec.dataset.btPw);

      function render(){
        const q = (searchEl ? searchEl.value : '').trim().toLowerCase();
        if (showTabs && tabsEl) {
          const cats = ['Todos'];
          records.forEach(r => { if (r.meta && r.meta.category && !cats.includes(r.meta.category)) cats.push(r.meta.category); });
          tabsEl.innerHTML = cats.length > 1 ? cats.map(c => '<button type="button" class="tab'+(c===activeCat?' active':'')+'" data-cat="'+esc(c)+'">'+esc(c)+'</button>').join('') : '';
        }
        const filtered = records.filter(r => {
          const m = r.meta;
          if (activeCat !== 'Todos' && (!m || m.category !== activeCat)) return false;
          if (!q) return true;
          const hay = m && (m.status==='open'||m.status==='unlocked') ? ((m.title||'')+' '+(m.subtitle||'')+' '+(m.category||'')).toLowerCase() : ('item '+r.index);
          return hay.includes(q);
        });
        if (!filtered.length) { itemsEl.innerHTML = '<div class="muted">Nenhum item encontrado.</div>'; return; }
        const pwA = mkPwAttr(activePws);
        itemsEl.innerHTML = filtered.map(r => {
          const m = r.meta;
          let ico = '⏳', ttl = 'Lendo Frame 0 (#'+r.index+')...', desc = '', metaTxt = '';
          if (m) {
            if (m.status === 'open' || m.status === 'unlocked') {
              ico = m.icon || (m.has_index ? '🌐' : '📦');
              ttl = m.title || ('Site #' + r.index);
              desc = m.subtitle || '';
              metaTxt = [m.category, m.version ? 'v'+m.version : '', fmtB(m.total_bytes)].filter(Boolean).join(' · ');
            } else {
              ico = '🔒';
              ttl = 'Item #' + r.index + ' — Protegido ou não elegível';
              desc = 'Clique para tentar abrir com senha';
            }
          }
          if (mode === 'cards') {
            return '<a class="card" href="'+esc(r.address)+'" data-btweb="1"'+pwA+'><div class="card-head"><span>'+esc(ico)+'</span><span>'+esc(ttl)+'</span></div>'+(desc?'<div class="card-desc">'+esc(desc)+'</div>':'')+(metaTxt?'<div class="card-meta"><span>'+esc(metaTxt)+'</span><span>Abrir →</span></div>':'')+'</a>';
          }
          return '<a class="chain-btn" href="'+esc(r.address)+'" data-btweb="1"'+pwA+'><div><strong>'+esc(ico)+' '+esc(ttl)+'</strong>'+(desc?'<div class="muted">'+esc(desc)+'</div>':'')+'</div><span class="muted">'+esc(metaTxt || 'Abrir →')+'</span></a>';
        }).join('');
      }

      if (tabsEl) tabsEl.onclick = e => { const b = e.target.closest('[data-cat]'); if (b) { activeCat = b.dataset.cat; render(); } };
      if (searchEl) searchEl.oninput = render;

      async function loadAll(passwords){
        activePws = Array.isArray(passwords) ? passwords.slice() : [];
        if (stEl) stEl.textContent = 'Consultando playlist...';
        try {
          const pl = await BT.playlistEntries(url);
          let list = (pl && pl.items) ? pl.items.slice() : [];
          if (rev) list.reverse();
          records = list.map((it, idx) => ({ index: idx + 1, id: it.id, address: it.address, meta: null }));
          if (stEl) stEl.textContent = records.length + ' item(ns) · lendo Frame 0 óptico...';
          render();
          let done = 0;
          await Promise.all(records.map(async (rec) => {
            try { rec.meta = await BT.peekItem(rec.address, activePws); }
            catch(_) { rec.meta = { status: 'locked_or_ineligible' }; }
            done++;
            if (stEl) stEl.textContent = done + '/' + records.length + ' lidos do Frame 0 (Zero-Trace)';
            render();
          }));
        } catch(err) {
          if (stEl) stEl.textContent = '⚠️ Prévia local / playlist indisponível (' + (err.message || err) + ')';
        }
      }
      if (unlockBtn) unlockBtn.onclick = () => {
        const pw = pwEl ? pwEl.value.trim() : '';
        loadAll(splitPws(pw));
      };
      loadAll(activePws);
    });

    // 2. Series Prev / Next navigation
    document.querySelectorAll('[data-bt-series]').forEach(async (nav) => {
      const url = nav.dataset.btSeries;
      if (!url) return;
      const pws = splitPws(nav.dataset.btPw);
      const pwA = mkPwAttr(pws);
      try {
        const [cur, pl] = await Promise.all([BT.currentAddress(), BT.playlistEntries(url)]);
        const list = (pl && pl.items) || [];
        const curID = (cur && cur.video_id) || '';
        const idx = list.findIndex(it => (curID && it.id === curID) || (cur && cur.address && it.address === cur.address));
        const prev = idx > 0 ? list[idx - 1] : null;
        const next = (idx >= 0 && idx < list.length - 1) ? list[idx + 1] : (idx < 0 && list.length ? list[0] : null);
        const [pm, nm] = await Promise.all([
          prev ? BT.peekItem(prev.address, pws).catch(() => null) : Promise.resolve(null),
          next ? BT.peekItem(next.address, pws).catch(() => null) : Promise.resolve(null)
        ]);
        const pLbl = pm && (pm.status==='open'||pm.status==='unlocked') ? pm.title : (prev ? 'Capítulo #' + prev.index : '');
        const nLbl = nm && (nm.status==='open'||nm.status==='unlocked') ? nm.title : (next ? 'Capítulo #' + next.index : '');
        nav.innerHTML =
          (prev ? '<a class="btn secondary" href="'+esc(prev.address)+'" data-btweb="1"'+pwA+'>◀ '+esc(pLbl)+'</a>' : '<span class="muted">Início da série</span>') +
          '<span class="muted">'+(idx>=0 ? ('Parte '+(idx+1)+' de '+list.length) : (list.length+' parte(s)'))+'</span>' +
          (next ? '<a class="btn primary" href="'+esc(next.address)+'" data-btweb="1"'+pwA+'>'+esc(nLbl)+' ▶</a>' : '<span class="muted">Última parte</span>');
      } catch(_) {
        nav.innerHTML = '<span class="muted">📖 Navegação em série ativa ao abrir no BrightWeb</span>';
      }
    });

    // 3. Silent Auto-Update Banner (reads Frame 0 of latest video in version playlist!)
    document.querySelectorAll('[data-bt-autoupdate]').forEach(async (bar) => {
      const url = bar.dataset.btAutoupdate;
      if (!url) return;
      const pws = splitPws(bar.dataset.btPw);
      const pwA = mkPwAttr(pws);
      try {
        const [cur, pl] = await Promise.all([BT.currentAddress(), BT.playlistEntries(url)]);
        const list = (pl && pl.items) || [];
        if (!list.length) return;
        const latest = list[list.length - 1];
        if (cur && cur.video_id && latest.id === cur.video_id) return;
        const meta = await BT.peekItem(latest.address, pws);
        if (!meta || (meta.status !== 'open' && meta.status !== 'unlocked')) return;
        const verStr = meta.version ? ('v' + meta.version) : (meta.title || 'Nova versão');
        bar.style.display = 'flex';
        bar.innerHTML = '<div>✨ <strong>Nova versão disponível:</strong> '+esc(meta.title || verStr)+(meta.version?' ('+esc(verStr)+')':'')+'</div><a class="btn primary" href="'+esc(latest.address)+'" data-btweb="1"'+pwA+'>Atualizar Agora →</a>';
      } catch(_) {}
    });
  }
  waitBridge(boot);
})();
</script>
`)
	}

	b.WriteString("</body>\n</html>\n")
	return b.String()
}

func (blk BuilderBlock) IconOr(fallback string) string {
	if strings.TrimSpace(blk.Label) != "" {
		return blk.Label
	}
	return fallback
}

func pwAttr(pw string) string {
	pw = strings.TrimSpace(pw)
	if pw == "" {
		return ""
	}
	return ` data-bt-pw="` + html.EscapeString(pw) + `"`
}

func urlQueryEscape(s string) string {
	var out bytes.Buffer
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			out.WriteByte(c)
		} else {
			out.WriteString(fmt.Sprintf("%%%02X", c))
		}
	}
	return out.String()
}

// ExportBuilderProject writes index.html, btweb-project.json, and copies any referenced local images into assets/.
func ExportBuilderProject(proj BuilderProject, targetDir string) (string, error) {
	if targetDir == "" {
		base := os.Getenv("LOCALAPPDATA")
		if base == "" {
			base = os.TempDir()
		}
		targetDir = filepath.Join(base, "YTCloud", "builder-staging", "site_"+time.Now().Format("20060102_150405"))
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return "", err
	}

	assetsDir := filepath.Join(targetDir, "assets")
	copied := map[string]string{}
	for i := range proj.Blocks {
		src := strings.Trim(strings.TrimSpace(proj.Blocks[i].ImagePath), `"`)
		if src == "" {
			continue
		}
		if rel, ok := copied[src]; ok {
			proj.Blocks[i].ImageRel = rel
			continue
		}
		st, err := os.Stat(src)
		if err != nil || st.IsDir() {
			continue
		}
		_ = os.MkdirAll(assetsDir, 0o755)
		ext := strings.ToLower(filepath.Ext(src))
		if ext == "" {
			ext = ".png"
		}
		rel := fmt.Sprintf("assets/img_%d%s", len(copied)+1, ext)
		dst := filepath.Join(targetDir, filepath.FromSlash(rel))
		if inF, err := os.Open(src); err == nil {
			if outF, err := os.Create(dst); err == nil {
				_, _ = io.Copy(outF, inF)
				_ = outF.Close()
				proj.Blocks[i].ImageRel = rel
				copied[src] = rel
			}
			_ = inF.Close()
		}
	}

	htmlStr := RenderBuilderHTML(proj, false)
	if err := os.WriteFile(filepath.Join(targetDir, "index.html"), []byte(htmlStr), 0o644); err != nil {
		return "", err
	}
	// Save btweb-project.json inside the folder so users can re-open and edit the site later!
	if projJSON, err := json.MarshalIndent(proj, "", "  "); err == nil {
		_ = os.WriteFile(filepath.Join(targetDir, "btweb-project.json"), projJSON, 0o644)
	}
	return targetDir, nil
}

// HTTP handlers for BrightWeb Built-in Web Builder
func (s *Server) handleBuilderPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "método não permitido")
		return
	}
	var proj BuilderProject
	if err := json.NewDecoder(r.Body).Decode(&proj); err != nil {
		writeError(w, 400, "JSON inválido")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(RenderBuilderHTML(proj, true)))
}

func (s *Server) handleBuilderExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "método não permitido")
		return
	}
	var req struct {
		Project   BuilderProject `json:"project"`
		TargetDir string         `json:"target_dir"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, 400, "JSON inválido")
		return
	}
	outDir, err := ExportBuilderProject(req.Project, strings.Trim(strings.TrimSpace(req.TargetDir), `"`))
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	writeJSON(w, map[string]any{
		"ok":        true,
		"folder":    outDir,
		"site_meta": req.Project.ToSiteMetadata(),
	})
}

func (s *Server) handleBuilderLoad(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Folder string `json:"folder"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, 400, "JSON inválido")
		return
	}
	dir := strings.Trim(strings.TrimSpace(req.Folder), `"`)
	raw, err := os.ReadFile(filepath.Join(dir, "btweb-project.json"))
	if err != nil {
		writeError(w, 400, "btweb-project.json não encontrado nesta pasta")
		return
	}
	var proj BuilderProject
	if err := json.Unmarshal(raw, &proj); err != nil {
		writeError(w, 400, "projeto inválido: "+err.Error())
		return
	}
	// Resolve relative assets back to absolute paths for live preview editing
	for i := range proj.Blocks {
		if proj.Blocks[i].ImageRel != "" {
			cand := filepath.Join(dir, filepath.FromSlash(proj.Blocks[i].ImageRel))
			if _, err := os.Stat(cand); err == nil {
				proj.Blocks[i].ImagePath = cand
			}
		}
	}
	writeJSON(w, map[string]any{"ok": true, "project": proj})
}

func (s *Server) handleBuilderAsset(w http.ResponseWriter, r *http.Request) {
	p := strings.Trim(strings.TrimSpace(r.URL.Query().Get("path")), `"`)
	if p == "" {
		http.NotFound(w, r)
		return
	}
	ext := strings.ToLower(filepath.Ext(p))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".bmp":
	default:
		http.Error(w, "tipo de imagem não suportado", 400)
		return
	}
	http.ServeFile(w, r, p)
}

func (s *Server) handlePickImage(w http.ResponseWriter, r *http.Request) {
	s.activeDialogs.Add(1)
	defer s.activeDialogs.Add(-1)
	paths, err := sysutil.PickFilesDialog("Selecionar Imagem (.png / .jpg / .webp / .gif)")
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	if len(paths) == 0 {
		writeJSON(w, map[string]any{"cancelled": true})
		return
	}
	writeJSON(w, map[string]any{"cancelled": false, "path": paths[0]})
}
