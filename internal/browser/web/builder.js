(() => {
  const $ = (id) => document.getElementById(id);
  const esc = (s) => String(s || '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  const bridge = () => window.__btwebBridge || {
    api: async (url, opts = {}) => {
      const r = await fetch(url, { headers: { 'Content-Type': 'application/json', ...(opts.headers || {}) }, ...opts });
      const d = await r.json().catch(() => ({}));
      if (!r.ok) throw new Error(d.error || 'Erro ' + r.status);
      return d;
    },
    toast: (m) => console.log(m),
    openPublishWithFolder: () => {}
  };

  let seq = 1;
  const uid = () => 'b' + (seq++) + '_' + Math.random().toString(36).slice(2, 6);

  const templates = {
    hub: () => ({
      title: 'Meu Portal BrightWeb',
      subtitle: 'Central de sites e downloads ópticos atualizada automaticamente via playlist Zero-Trace',
      icon: '☀️',
      category: 'Portal',
      version: '1.0',
      theme: 'dark-neon',
      accent: '#38bdf8',
      blocks: [
        { id: uid(), type: 'hero', title: 'Meu Portal BrightWeb', subtitle: 'Links e arquivos ópticos sem rastros públicos', label: '☀️' },
        {
          id: uid(), type: 'playlist', title: '🔗 Conteúdos em Cadeia (Zero-Trace)',
          url: '', style: 'cards', show_search: true, show_tabs: true, show_unlock: true, reverse: true
        },
        { id: uid(), type: 'divider' },
        { id: uid(), type: 'text', content: 'Os títulos dos botões acima são lidos diretamente do Frame 0 de cada vídeo óptico — nunca do título do YouTube.', align: 'center' }
      ]
    }),
    card: () => ({
      title: 'Cartão Pessoal',
      subtitle: 'Desenvolvedor · Pesquisa Óptica · Projetos',
      icon: '👤',
      category: 'Perfil',
      version: '1.0',
      theme: 'gradient',
      accent: '#a78bfa',
      blocks: [
        { id: uid(), type: 'hero', title: 'Olá, eu sou Fulano', subtitle: 'Criador na Internet Óptica BrightWeb', label: '🚀' },
        { id: uid(), type: 'text', content: 'Bem-vindo ao meu espaço independente hospedado em vídeo óptico. Clique nos botões abaixo para explorar meus projetos.', align: 'center' },
        { id: uid(), type: 'button', label: '🌐 Abrir Meu Projeto Principal', url: 'btweb://', style: 'primary', align: 'center' },
        {
          id: uid(), type: 'cards', items: [
            { icon: '🎮', title: 'Jogos & Demos', desc: 'Experimentos leves em HTML/Canvas', url: 'btweb://' },
            { icon: '📦', title: 'Downloads Públicos', desc: 'Arquivos e materiais compartilhados', url: 'btweb://' }
          ]
        }
      ]
    }),
    blog: () => ({
      title: 'Capítulo 1 — Introdução',
      subtitle: 'Artigo em série com navegação automática Anterior/Próximo',
      icon: '📰',
      category: 'Artigos',
      version: '1.0',
      theme: 'retro-paper',
      accent: '#b45309',
      blocks: [
        { id: uid(), type: 'autoupdate', url: '' },
        { id: uid(), type: 'hero', title: 'Capítulo 1 — Introdução', subtitle: 'Publicado na BrightNet · Zero-Trace', label: '📰' },
        { id: uid(), type: 'text', content: 'Escreva aqui o conteúdo do seu artigo, tutorial ou capítulo.\n\nVocê pode adicionar imagens, divisores e conectar todos os capítulos em cadeia usando o bloco Série ◀/▶ abaixo.', align: 'left' },
        { id: uid(), type: 'series', url: '' }
      ]
    }),
    gallery: () => ({
      title: 'Galeria de Fotos',
      subtitle: 'Álbum fotográfico compacto em vídeo óptico',
      icon: '🖼️',
      category: 'Fotos',
      version: '1.0',
      theme: 'light-clean',
      accent: '#0284c7',
      blocks: [
        { id: uid(), type: 'hero', title: 'Minha Galeria', subtitle: 'Memórias preservadas em vídeo', label: '🖼️' },
        { id: uid(), type: 'image', image_path: '', caption: 'Escolha uma foto clicando em 📂 no bloco à esquerda' },
        { id: uid(), type: 'text', content: 'Adicione quantas imagens quiser — todas serão empacotadas automaticamente na pasta do site.', align: 'center' }
      ]
    })
  };

  let proj = templates.hub();
  let previewTimer = null;

  const blockLabels = {
    hero: '🦸 Capa / Hero',
    heading: '📝 Título / Seção',
    text: '📄 Parágrafo / Texto',
    button: '🔘 Botão / Link',
    image: '🖼️ Imagem',
    cards: '🃏 Grade de Cards',
    playlist: '🔗 Cadeia de Playlist (Zero-Trace)',
    series: '📖 Navegação de Série (◀/▶)',
    autoupdate: '🔄 Alerta de Nova Versão',
    divider: '➖ Divisor',
    html: '💻 HTML Livre'
  };

  const syncMetaInputs = () => {
    if ($('wb-title')) $('wb-title').value = proj.title || '';
    if ($('wb-subtitle')) $('wb-subtitle').value = proj.subtitle || '';
    if ($('wb-icon')) $('wb-icon').value = proj.icon || '';
    if ($('wb-category')) $('wb-category').value = proj.category || '';
    if ($('wb-version')) $('wb-version').value = proj.version || '';
    if ($('wb-theme')) $('wb-theme').value = proj.theme || 'dark-neon';
    if ($('wb-accent')) $('wb-accent').value = proj.accent || '#38bdf8';
  };

  const refreshPreview = (immediate) => {
    const run = async () => {
      const frame = $('wb-preview-frame');
      if (!frame) return;
      try {
        const resp = await fetch('/api/builder/preview', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(proj)
        });
        if (!resp.ok) return;
        const htmlStr = await resp.text();
        // Inject lightweight BTWeb bridge into builder preview iframe so playlist chains work LIVE in preview too!
        const bridgeStub = `<script>(function(){var q=1,p={};window.addEventListener('message',function(e){var m=e&&e.data;if(!m||m.type!=='btweb-api-res'||!p[m.reqId])return;var h=p[m.reqId];delete p[m.reqId];if(m.ok)h.res(m.data);else h.rej(new Error(m.error||'erro'));});function call(a,d){return new Promise(function(res,rej){var id='wb_'+(q++);p[id]={res:res,rej:rej};window.parent.postMessage({type:'btweb-api-req',reqId:id,action:a,payload:d||{}},'*');});}window.BTWeb={navigate:function(u){},currentAddress:function(){return call('current_address',{});},playlistEntries:function(u,f){return call('playlist_entries',{url:u,force_reload:!!f});},peekItem:function(a,pw){return call('peek_item',{address:a,passwords:pw||[]});}};})();<\/script>`;
        frame.srcdoc = htmlStr.replace('</body>', bridgeStub + '</body>');
        if ($('wb-preview-info')) {
          const kb = (new Blob([htmlStr]).size / 1024).toFixed(1);
          $('wb-preview-info').textContent = `Prévia ao vivo · HTML: ~${kb} KB · ${proj.blocks.length} bloco(s)`;
        }
      } catch (_) {}
    };
    clearTimeout(previewTimer);
    if (immediate) run();
    else previewTimer = setTimeout(run, 220);
  };

  const renderBlocks = () => {
    const list = $('wb-blocks-list');
    if (!list) return;
    if (!proj.blocks.length) {
      list.innerHTML = '<div class="muted" style="text-align:center;padding:18px">Clique em qualquer bloco acima para começar a montar seu site!</div>';
      return;
    }
    list.innerHTML = proj.blocks.map((blk, i) => {
      let body = '';
      if (blk.type === 'hero') {
        body = `
          <input type="text" data-k="title" placeholder="Título principal" value="${esc(blk.title)}">
          <input type="text" data-k="subtitle" placeholder="Subtítulo / bio" value="${esc(blk.subtitle)}">
          <input type="text" data-k="label" placeholder="Ícone/Emoji (opcional)" value="${esc(blk.label)}">`;
      } else if (blk.type === 'heading') {
        body = `
          <input type="text" data-k="title" placeholder="Título da seção" value="${esc(blk.title)}">
          <select data-k="align"><option value="left" ${blk.align==='left'?'selected':''}>Alinhar à esquerda</option><option value="center" ${blk.align==='center'?'selected':''}>Centralizar</option><option value="right" ${blk.align==='right'?'selected':''}>Alinhar à direita</option></select>`;
      } else if (blk.type === 'text') {
        body = `
          <textarea rows="3" data-k="content" placeholder="Escreva seu texto aqui...">${esc(blk.content)}</textarea>
          <select data-k="align"><option value="left" ${blk.align==='left'?'selected':''}>Esquerda</option><option value="center" ${blk.align==='center'?'selected':''}>Centralizado</option><option value="right" ${blk.align==='right'?'selected':''}>Direita</option></select>`;
      } else if (blk.type === 'button') {
        body = `
          <input type="text" data-k="label" placeholder="Texto do botão" value="${esc(blk.label)}">
          <input type="text" data-k="url" placeholder="Link btweb://ID ou https://..." value="${esc(blk.url)}">
          <input type="text" data-k="password" placeholder="🔑 Senha de desbloqueio automático (opcional · use || p/ +1 camada)" value="${esc(blk.password)}">
          <div style="font-size:10.5px;margin-top:4px;padding:6px 8px;border-radius:6px;background:rgba(245,158,11,.12);border:1px solid rgba(245,158,11,.35);color:#fde68a;line-height:1.35">⚠️ <strong>Atenção:</strong> Nunca compartilhe arquivos pessoais por meio de botões com senha inclusa — principalmente se o seu site não possuir senha!</div>
          <div class="row-2" style="margin-top:4px">
            <select data-k="style"><option value="primary" ${blk.style!=='secondary'?'selected':''}>Destaque</option><option value="secondary" ${blk.style==='secondary'?'selected':''}>Secundário</option></select>
            <select data-k="align"><option value="center" ${blk.align==='center'?'selected':''}>Centralizado</option><option value="left" ${blk.align==='left'?'selected':''}>Esquerda</option><option value="right" ${blk.align==='right'?'selected':''}>Direita</option></select>
          </div>`;
      } else if (blk.type === 'image') {
        body = `
          <div style="display:flex;gap:4px;align-items:center">
            <input type="text" data-k="image_path" placeholder="Caminho da imagem (.png/.jpg/.webp)..." value="${esc(blk.image_path)}" style="flex:1">
            <button type="button" class="btn sm" data-pick-img="${i}" style="margin-top:4px">📂</button>
          </div>
          <input type="text" data-k="caption" placeholder="Legenda (opcional)" value="${esc(blk.caption)}">`;
      } else if (blk.type === 'cards') {
        const items = blk.items || [];
        body = items.map((it, ci) => `
          <div style="border:1px solid var(--border);border-radius:7px;padding:6px;margin-top:5px;background:rgba(0,0,0,.15)">
            <div style="display:flex;gap:4px">
              <input type="text" data-ci="${ci}" data-ck="icon" placeholder="🌐" value="${esc(it.icon)}" style="width:42px;text-align:center">
              <input type="text" data-ci="${ci}" data-ck="title" placeholder="Título do card" value="${esc(it.title)}" style="flex:1">
              <button type="button" class="btn sm" data-del-card="${ci}" style="margin-top:4px">✕</button>
            </div>
            <input type="text" data-ci="${ci}" data-ck="desc" placeholder="Descrição curta" value="${esc(it.desc)}">
            <input type="text" data-ci="${ci}" data-ck="url" placeholder="btweb://... ou link" value="${esc(it.url)}">
            <input type="text" data-ci="${ci}" data-ck="password" placeholder="🔑 Senha automática do card (opcional · use || p/ +1 camada)" value="${esc(it.password)}">
          </div>`).join('') + `<div style="font-size:10px;margin-top:4px;padding:5px 7px;border-radius:6px;background:rgba(245,158,11,.10);border:1px solid rgba(245,158,11,.30);color:#fde68a;line-height:1.35">⚠️ Nunca compartilhe arquivos pessoais em botões/cards com senha inclusa, principalmente se o seu site não possuir senha.</div><button type="button" class="btn sm" data-add-card="1" style="margin-top:6px">➕ Adicionar Card</button>`;
      } else if (blk.type === 'playlist') {
        body = `
          <input type="text" data-k="title" placeholder="Título da seção (ex.: Meus Vídeos / Downloads)" value="${esc(blk.title)}">
          <textarea rows="2" data-k="url" placeholder="URL da playlist/canal do YouTube (ou 1 vídeo .mp4 / btweb:// por linha)...">${esc(blk.url)}</textarea>
          <input type="text" data-k="password" placeholder="🔑 Senha automática dos itens da playlist (opcional · use || p/ +1 camada)" value="${esc(blk.password)}">
          <div style="font-size:10px;margin-top:3px;padding:5px 7px;border-radius:6px;background:rgba(245,158,11,.10);border:1px solid rgba(245,158,11,.30);color:#fde68a;line-height:1.35">⚠️ Nunca compartilhe arquivos pessoais com senha inclusa na página, principalmente se o seu site não possuir senha.</div>
          <div class="muted" style="font-size:10.5px;margin-top:3px">🔒 Zero-Trace: ignora títulos do YouTube e lê o título real do Frame 0 de cada vídeo!</div>
          <select data-k="style"><option value="buttons" ${blk.style!=='cards'?'selected':''}>Estilo: Botões em Lista</option><option value="cards" ${blk.style==='cards'?'selected':''}>Estilo: Grade de Cards</option></select>
          <div style="display:flex;gap:10px;flex-wrap:wrap;margin-top:6px;font-size:11px">
            <label><input type="checkbox" data-chk="show_search" ${blk.show_search?'checked':''}> Busca</label>
            <label><input type="checkbox" data-chk="show_tabs" ${blk.show_tabs?'checked':''}> Abas por Categoria</label>
            <label><input type="checkbox" data-chk="show_unlock" ${blk.show_unlock?'checked':''}> Campo Senha</label>
            <label><input type="checkbox" data-chk="reverse" ${blk.reverse?'checked':''}> Recentes primeiro</label>
          </div>`;
      } else if (blk.type === 'series') {
        body = `
          <input type="text" data-k="url" placeholder="URL da playlist da série (gera ◀ Anterior | Próximo ▶ pelo Frame 0)" value="${esc(blk.url)}">
          <input type="text" data-k="password" placeholder="🔑 Senha automática da série (opcional · use || p/ +1 camada)" value="${esc(blk.password)}">`;
      } else if (blk.type === 'autoupdate') {
        body = `
          <input type="text" data-k="url" placeholder="URL da playlist de versões (avisa quando houver versão mais nova!)" value="${esc(blk.url)}">
          <input type="text" data-k="password" placeholder="🔑 Senha automática da nova versão (opcional · use || p/ +1 camada)" value="${esc(blk.password)}">`;
      } else if (blk.type === 'html') {
        body = `<textarea rows="3" data-k="content" placeholder="<div>HTML/CSS customizado...</div>">${esc(blk.content)}</textarea>`;
      } else if (blk.type === 'divider') {
        body = `<div class="muted" style="font-size:11px">Linha horizontal separadora</div>`;
      }

      return `
        <div class="wb-blk" data-idx="${i}">
          <div class="wb-blk-head">
            <span class="wb-blk-tag">${blockLabels[blk.type] || blk.type}</span>
            <div class="wb-blk-acts">
              <button type="button" data-act="up" title="Subir">↑</button>
              <button type="button" data-act="down" title="Descer">↓</button>
              <button type="button" data-act="dup" title="Duplicar">⧉</button>
              <button type="button" data-act="del" title="Remover">✕</button>
            </div>
          </div>
          ${body}
        </div>`;
    }).join('');
  };

  const openBuilder = () => {
    syncMetaInputs();
    renderBlocks();
    $('modal-builder')?.classList.remove('hidden');
    refreshPreview(true);
  };
  const closeBuilder = () => $('modal-builder')?.classList.add('hidden');

  if ($('btn-open-builder')) $('btn-open-builder').onclick = openBuilder;
  if ($('btn-home-builder')) $('btn-home-builder').onclick = openBuilder;
  if ($('btn-close-builder')) $('btn-close-builder').onclick = closeBuilder;

  // Templates
  document.querySelectorAll('[data-wb-tpl]').forEach((btn) => {
    btn.onclick = () => {
      const fn = templates[btn.dataset.wbTpl];
      if (!fn) return;
      proj = fn();
      syncMetaInputs();
      renderBlocks();
      refreshPreview(true);
    };
  });

  // Meta & Theme inputs
  const bindMeta = (id, key) => {
    const el = $(id);
    if (!el) return;
    el.oninput = (e) => { proj[key] = e.target.value; refreshPreview(false); };
    el.onchange = (e) => { proj[key] = e.target.value; refreshPreview(true); };
  };
  bindMeta('wb-title', 'title');
  bindMeta('wb-subtitle', 'subtitle');
  bindMeta('wb-icon', 'icon');
  bindMeta('wb-category', 'category');
  bindMeta('wb-version', 'version');
  bindMeta('wb-theme', 'theme');
  bindMeta('wb-accent', 'accent');

  // Add blocks
  document.querySelectorAll('[data-wb-add]').forEach((btn) => {
    btn.onclick = () => {
      const t = btn.dataset.wbAdd;
      const def = { id: uid(), type: t };
      if (t === 'hero') Object.assign(def, { title: proj.title || 'Título Principal', subtitle: proj.subtitle || '', label: proj.icon || '☀️' });
      else if (t === 'heading') Object.assign(def, { title: 'Nova Seção', align: 'left' });
      else if (t === 'text') Object.assign(def, { content: 'Digite seu texto aqui...', align: 'left' });
      else if (t === 'button') Object.assign(def, { label: 'Abrir Site', url: 'btweb://', style: 'primary', align: 'center' });
      else if (t === 'cards') Object.assign(def, { items: [{ icon: '🌐', title: 'Card 1', desc: 'Descrição curta', url: 'btweb://' }] });
      else if (t === 'playlist') Object.assign(def, { title: '🔗 Cadeia de Playlist', url: '', style: 'cards', show_search: true, show_tabs: true, show_unlock: true });
      else if (t === 'html') Object.assign(def, { content: '<p>Bloco HTML personalizado</p>' });
      proj.blocks.push(def);
      renderBlocks();
      refreshPreview(true);
    };
  });

  // Block list delegated events
  const blkList = $('wb-blocks-list');
  if (blkList) {
    blkList.addEventListener('input', (e) => {
      const box = e.target.closest('.wb-blk');
      if (!box) return;
      const idx = parseInt(box.dataset.idx, 10);
      const blk = proj.blocks[idx];
      if (!blk) return;
      if (e.target.dataset.k) {
        blk[e.target.dataset.k] = e.target.value;
        refreshPreview(false);
      } else if (e.target.dataset.ci !== undefined && e.target.dataset.ck) {
        const ci = parseInt(e.target.dataset.ci, 10);
        if (blk.items && blk.items[ci]) {
          blk.items[ci][e.target.dataset.ck] = e.target.value;
          refreshPreview(false);
        }
      }
    });
    blkList.addEventListener('change', (e) => {
      const box = e.target.closest('.wb-blk');
      if (!box) return;
      const idx = parseInt(box.dataset.idx, 10);
      const blk = proj.blocks[idx];
      if (!blk) return;
      if (e.target.dataset.chk) {
        blk[e.target.dataset.chk] = !!e.target.checked;
        refreshPreview(true);
      } else if (e.target.tagName === 'SELECT' && e.target.dataset.k) {
        blk[e.target.dataset.k] = e.target.value;
        refreshPreview(true);
      }
    });
    blkList.addEventListener('click', async (e) => {
      const box = e.target.closest('.wb-blk');
      if (!box) return;
      const idx = parseInt(box.dataset.idx, 10);
      const blk = proj.blocks[idx];
      if (!blk) return;
      const act = e.target.closest('[data-act]')?.dataset.act;
      if (act === 'up' && idx > 0) {
        [proj.blocks[idx - 1], proj.blocks[idx]] = [proj.blocks[idx], proj.blocks[idx - 1]];
        renderBlocks(); refreshPreview(true);
      } else if (act === 'down' && idx < proj.blocks.length - 1) {
        [proj.blocks[idx + 1], proj.blocks[idx]] = [proj.blocks[idx], proj.blocks[idx + 1]];
        renderBlocks(); refreshPreview(true);
      } else if (act === 'dup') {
        const cp = JSON.parse(JSON.stringify(blk)); cp.id = uid();
        proj.blocks.splice(idx + 1, 0, cp);
        renderBlocks(); refreshPreview(true);
      } else if (act === 'del') {
        proj.blocks.splice(idx, 1);
        renderBlocks(); refreshPreview(true);
      } else if (e.target.closest('[data-add-card]')) {
        blk.items = blk.items || [];
        blk.items.push({ icon: '✨', title: 'Novo Card', desc: '', url: 'btweb://' });
        renderBlocks(); refreshPreview(true);
      } else if (e.target.closest('[data-del-card]')) {
        const ci = parseInt(e.target.closest('[data-del-card]').dataset.delCard, 10);
        blk.items.splice(ci, 1);
        renderBlocks(); refreshPreview(true);
      } else if (e.target.closest('[data-pick-img]')) {
        try {
          const res = await bridge().api('/api/system/pick-image');
          if (!res.cancelled && res.path) {
            blk.image_path = res.path;
            renderBlocks(); refreshPreview(true);
          }
        } catch (err) { bridge().toast('⚠️ ' + err.message); }
      }
    });
  }

  // Viewport toggle & refresh
  if ($('btn-wb-vp-desk')) $('btn-wb-vp-desk').onclick = () => {
    $('wb-preview-frame')?.classList.remove('mobile');
    $('btn-wb-vp-desk')?.classList.add('active');
    $('btn-wb-vp-mob')?.classList.remove('active');
  };
  if ($('btn-wb-vp-mob')) $('btn-wb-vp-mob').onclick = () => {
    $('wb-preview-frame')?.classList.add('mobile');
    $('btn-wb-vp-mob')?.classList.add('active');
    $('btn-wb-vp-desk')?.classList.remove('active');
  };
  if ($('btn-wb-refresh')) $('btn-wb-refresh').onclick = () => refreshPreview(true);

  // Load saved project folder
  if ($('btn-wb-load-folder')) {
    $('btn-wb-load-folder').onclick = async () => {
      try {
        const pick = await bridge().api('/api/system/pick-folder');
        if (pick.cancelled || !pick.path) return;
        const res = await bridge().api('/api/builder/load', { method: 'POST', body: JSON.stringify({ folder: pick.path }) });
        if (res.project) {
          proj = res.project;
          syncMetaInputs();
          renderBlocks();
          refreshPreview(true);
          bridge().toast('✅ Projeto carregado para edição!');
        }
      } catch (err) { bridge().toast('⚠️ ' + err.message); }
    };
  }

  // Save site folder to disk
  if ($('btn-wb-save-folder')) {
    $('btn-wb-save-folder').onclick = async () => {
      try {
        const pick = await bridge().api('/api/system/pick-folder');
        if (pick.cancelled || !pick.path) return;
        const res = await bridge().api('/api/builder/export', { method: 'POST', body: JSON.stringify({ project: proj, target_dir: pick.path }) });
        bridge().toast('✅ Site salvo em: ' + res.folder);
      } catch (err) { bridge().toast('⚠️ ' + err.message); }
    };
  }

  // 1-click Export + Open Publish Modal with Zero-Trace Frame-0 SiteMeta prefilled!
  if ($('btn-wb-publish')) {
    $('btn-wb-publish').onclick = async () => {
      try {
        const res = await bridge().api('/api/builder/export', { method: 'POST', body: JSON.stringify({ project: proj }) });
        closeBuilder();
        bridge().openPublishWithFolder(res.folder, res.site_meta);
        bridge().toast('🎬 Site pronto! Escolha o estilo visual e clique em Gerar Vídeo.');
      } catch (err) { bridge().toast('⚠️ ' + err.message); }
    };
  }
})();
