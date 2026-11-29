<p align="center">
  <img src="assets/brightweb.png" alt="BrightWeb Logo" width="128" />
</p>

<h1 align="center">BrightWeb v0.702</h1>

<p align="center">
  <strong>Navegador experimental, Web Builder Zero-Trace e publicador de sites em vídeo óptico (protocolo <code>btweb://</code> · BrightNet/3)</strong><br/>
  Executável único para Windows · Construtor Visual + Cadeias de Playlist Zero-Trace · Chroma Key · Sandbox White-Hat
</p>

---

## 🔬 Intuito Científico e Pesquisa White-Hat

O **BrightWeb** e o **BrightVault** (ecossistema **BrightNet**) são projetos abertos de pesquisa científica e engenharia experimental dedicados ao estudo da **resistência, integridade e transmissão de dados binários através de canais ruidosos com compressão severa com perdas** — especificamente codecs modernos de vídeo (H.264, VP9 e AV1) sob transcodificação agressiva, redução de bitrate variável (VBR) e subamostragem cromática (`YUV420p`). A investigação abrange teoria da informação aplicada, códigos corretores de erros Reed-Solomon intra-frame e inter-frame (*Cross-Frame RS*), esteganografia óptica resiliente, compressão com dicionários pré-treinados e protocolos de carregamento progressivo inspirados em HTTP/3 e armazenamento endereçável por conteúdo (CAS).

Todo o ecossistema é desenvolvido sob rigorosos princípios **White-Hat**, com código aberto, transparência total e finalidade estritamente educacional e defensiva: o BrightWeb renderiza páginas dentro de um *sandbox* isolado sem `allow-same-origin` e com **CSP Offline ativo por padrão** (impedindo vazamento de IP ou requisições externas não autorizadas), não opera servidores centrais nem mantém listas oficiais de sites de terceiros (a agenda **Minha Lista** é 100% local no dispositivo do usuário), e toda a criptografia (*Argon2id + AES-256-GCM + XChaCha20-Poly1305*) é executada exclusivamente no computador do usuário.

---

## ✨ Novidades da v0.702

- **🧱 Web Builder Integrado (`Criar Site`):** crie sites diretamente no BrightWeb sem saber programar, com **4 templates prontos**, **5 temas**, **prévia ao vivo Desktop/Mobile**, **11 blocos** (Hero, Título, Texto, Botão, Imagem, Grade de Cards, HTML livre, Divisor e blocos recursivos), salvamento/edição de projeto (`btweb-project.json`) e publicação em 1 clique.
- **🔗 Cadeias Recursivas Zero-Trace (Frame 0 Óptico):**
  - **Cadeia de Playlist (`playlist`):** conecte uma playlist do YouTube e gere botões/cards dinamicamente conforme novos vídeos são publicados — **ignorando 100% os títulos públicos do YouTube** e lendo o título, ícone, categoria e versão reais diretamente do **Frame 0 óptico** de cada vídeo (com busca, abas automáticas por categoria e campo de desbloqueio).
  - **Navegação em Série (`◀ Anterior / Próximo ▶`)** e **Alerta Silencioso de Nova Versão (`autoupdate`)** movidos por Frame 0.
- **🔑 Senha de Desbloqueio Automático nos Botões/Cards/Playlists (`data-bt-pw`):** opção para abrir sub-sites ou downloads protegidos em 1 clique (inclusive multi-camada com `||`), com **aviso de segurança integrado** para nunca compartilhar arquivos pessoais por meio de botões com senha inclusa (especialmente em sites abertos sem senha).
- **🕵️ Plausible Deniability Padrão + Central de Downloads Públicos:** links protegidos ou vídeos comuns não elegíveis exibem a mesma tela neutra de desbloqueio (até 5 camadas de senha), e pacotes públicos do **BrightVault** (com ou sem senha, mesmo sem `index.html`) abrem automaticamente com índice de arquivos e botões diretos **`⬇️ Baixar`**.
- **🟩 Chroma Key Foreground Overlay (`ProfileChromaKey`) + Novas Máscaras:** publique sites com vídeo/PNG/WebP transparente e texto HD em primeiro plano, exclusão inteligente de bordas/semitransparência, **Header Ring Adaptativo Duplo** e prévia GIF ao vivo com visualizador de máscara.

### Destaques acumulados da v0.701
- **📡 Streaming Direto Online + Carregamento Progressivo por Camadas** e **Protocolos BrightNet/3** (Zero Head-of-Line Blocking, Critical Path, `WebDictV1`, Cache CAS em 0 ms).
- **📒 Agenda DNS Local (`Minha Lista`)** com pastas/subpastas, Drag-and-Drop, importação/exportação e **Estúdio de Publicação com barra inferior e cancelamento real**.

---

## Como baixar e usar (Windows)

Você **não precisa instalar Go, Python nem dependências manualmente**:

1. Baixe **`BrightWeb.exe`** diretamente da página de **[Releases](https://github.com/brightbringer/BrightWeb/releases)** (ou clique em **Code → Download ZIP** e extraia a pasta).
2. Dê **duplo clique em `BrightWeb.exe`**.
3. O BrightWeb inicia seu motor local seguro (`127.0.0.1`) e abre automaticamente o navegador desktop com suporte nativo ao protocolo **`btweb://`**.

> **FFmpeg e yt-dlp:** para manter o executável leve, `ffmpeg` e `yt-dlp` não são embutidos no `.exe`. O BrightWeb usa automaticamente os binários em `%LOCALAPPDATA%\YTCloud\bin` ou no `PATH`.

---

## Como compilar a partir do código-fonte

Requisitos: **Go 1.24+** (Windows 64-bit).

```powershell
.\build.ps1
```

Ou manualmente:

```powershell
$env:CGO_ENABLED = "0"
go build -ldflags="-H=windowsgui" -o BrightWeb.exe ./cmd/ytbrowser
```

---

## Licença

Distribuído sob a licença MIT. Veja [LICENSE](LICENSE) para mais detalhes.
