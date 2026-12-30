# Arquitectura de Playme

Documento de arquitectura real, extraído del código fuente (backend Go + frontend React). No es aspiracional: describe lo que el sistema hace hoy.

## 1. Visión general

Playme es un reproductor de música personal tipo "YouTube Music self-hosted":

- **Backend**: daemon Go (`playme-daemon`) que sirve la API HTTP, sirve el frontend estático, gestiona descargas con `yt-dlp` y reproduce audio con **mpv** vía IPC.
- **Estado y bus**: **Redis** es la única persistencia y el bus de eventos (streams, hashes, listas, claves y pub/sub). No hay base de datos SQL.
- **Frontend**: SPA en React + TypeScript (Vite), servida por el propio daemon desde `dist/frontend`. Se comunica por HTTP REST + Server-Sent Events (SSE).

```
┌────────────┐   HTTP REST + SSE    ┌──────────────────────────────────┐
│  SPA React │ ◄──────────────────► │  playme-daemon (Go)              │
│  (Vite)    │                      │  ├─ httpapi.Server  (REST + SSE) │
└────────────┘                      │  ├─ workers.Manager (descargas,  │
                                    │  │    cola, autoAdvance)         │
                                    │  └─ mpv.Player     (IPC mpv)     │
                                    └───────┬──────────────┬──────────┘
                                            │              │
                                       Redis (estado    mpv (proceso
                                       + pub/sub)       de audio)
```

## 2. Componentes del backend

### 2.1 Arranque — `cmd/playme-daemon/main.go`

1. `config.Load()` — configuración por entorno: `IAVI_LISTEN_ADDR` (def. `127.0.0.1:8080`), `IAVI_REDIS_ADDR` (def. `127.0.0.1:6379`), `IAVI_FRONTEND_DIR` (def. `./dist/frontend`), `STATE_DIRECTORY` (def. `/var/lib/playme`), `IAVI_DOWNLOAD_DIR` (def. `/var/lib/playme/downloads`) y `IAVI_ALLOW_ORIGIN` — orígenes CORS permitidos separados por comas (def. `http://127.0.0.1:5173,tauri://localhost`, pensado para el dev server de Vite y una shell Tauri).
2. `signal.NotifyContext` para SIGTERM/SIGINT — todo el ciclo de vida cuelga de este contexto.
3. `redisx.New()` — cliente Redis con `PING` inicial (falla rápido si no hay Redis).
4. `mpv.New(stateDir)` + `player.Start()` — arranque del proceso mpv (un fallo solo se loguea: mpv es **perezoso** y se reintenta al primer control).
5. `workers.NewManager(rdb, cfg, player)` + `wm.Start()` — lanza el loop de workers.
6. `httpapi.NewServer(...)` + `http.Server.ListenAndServe()` en goroutine.

Shutdown ordenado: señal → `srv.Close()` (cierra los SSE `/events` de inmediato; sin esto Shutdown agotaba el timeout esperando al navegador y parecía ignorar SIGTERM) → `httpSrv.Shutdown(5s)` con `httpSrv.Close()` de red de seguridad → `wm.Stop()` → `player.Shutdown()` → `rdb.Close()`. Verificado: muere en ~1-2 s con mpv y socket limpiados. El frontend se resuelve relativo al ejecutable (`dist/bin/../frontend`): un solo origen canónico en `repo/dist/`, sin copias al workspace. Build completo con `make` en la raíz. Harness de prueba: `scripts/sigterm-test.sh`.

### 2.2 `internal/redisx` — el estado en Redis

Toda la persistencia vive bajo el prefijo `iavi:playme:`:

| Clave / canal | Tipo | Contenido |
|---|---|---|
| `stream:downloads` | stream | Trabajos de descarga pendientes (consumer group `playme-workers`) |
| `stream:history` | stream | Historial append-only |
| `channel:events` | pub/sub | Eventos de dominio: `download`, `queue`, `favorite`, `history`, `settings`, `playlist`… |
| `channel:player` | pub/sub | Eventos del reproductor: acciones de control y estado de mpv |
| `queue` | string JSON | Cola de reproducción actual (array de pistas) |
| `queue:index` | string | Índice actual dentro de la cola (persistido para reinicios) |
| `shuffle` | string | `"1"`/`"0"` — modo aleatorio persistente |
| `settings` | string JSON | Ajustes (quality, format, download_dir, theme, **compact_mode**…) |
| `catalog` | hash | Catálogo de descargas completadas, id → JSON |
| `downloads` | hash | Estado de todos los trabajos de descarga, id → JSON |
| `favorites` | list | Favoritos (LPUSH de JSON) |
| `history` | list | Historial (LPUSH de JSON) |
| `playlists` | hash | Playlists del usuario: id → JSON `{name, tracks[]}` |

Implicación clave: **Redis es la fuente de verdad**. El daemon es reiniciable sin perder cola, índice, shuffle ni settings; el estado se rehidrata desde Redis.

### 2.3 `internal/mpv` — control del proceso de audio

`mpv.Player` envuelve un proceso hijo `mpv` controlado por su **socket IPC JSON**:

- **Socket por proceso**: `stateDir/mpv-<pid>.sock`. Un mpv huérfano de un daemon anterior no colisiona con el nuevo. Al arrancar se limpian sockets `mpv-*.sock` huérfanos y `Shutdown()` borra el propio.
- mpv arranca en modo idle; la carga real se hace con `loadfile` cuando hay algo que reproducir.
- **Comandos** (JSON IPC con `request_id`): `loadfile`, `set_property pause`, `stop`, `seek`, `set_property volume`, y consultas `get_property` (p. ej. `idle-active` con `request_id` fijo 9001).
- **Observación de propiedades** con ids numéricos fijos (`propInterfaceID`): `time-pos`=1, `duration`, `pause`, `volume`… mpv emite `property-change` y el player mantiene su `State` interno **sin polling**.
- **Estado interno** (`State`): `status` (`stopped`/`playing`/`paused`/`loading`), `playing`, pista actual, posición, duración, volumen. `Snapshot()` devuelve copia consistente bajo mutex; `Sync()` refresca antes de servir el estado por HTTP.
- **Eventos de fin de pista**: mpv emite `end-file`; cuando la razón es `eof` (la pista terminó de forma natural) se notifica al `workers.Manager`, que decide el avance automático (§2.4). Un `end-file` por `stop` explícito o por reemplazo de `loadfile` **no** dispara avance.
- **mpv perezoso/auto-recuperación**: `Available()` indica si el proceso vive; el handler HTTP de control y `Manager.Control` llaman a `player.Start()` si mpv murió, de modo que el reproductor se auto-recupera en el primer uso.

### 2.4 `internal/workers` — descargas, cola y reproducción continua

`workers.Manager` tiene dos responsabilidades: consumir trabajos de descarga y gobernar la cola de reproducción.

**Arranque (`Start`)**: crea el consumer group `playme-workers` sobre el stream de descargas (`XGroupCreateMkStream`), rehidrata el flag de shuffle desde Redis y lanza `loop()` en goroutine.

**Loop de descargas**: `XReadGroup` con `Block: 2s` sobre `stream:downloads` (`>` = solo mensajes nuevos del grupo). Cada mensaje se procesa en `process()` y se hace `XAck`:

1. **Hardening**: la URL nunca puede empezar por `-` y `format`/`quality` pasan por `campoSeguro` — son argv de yt-dlp, así se evita inyección de flags.
2. Ejecuta `yt-dlp -x --audio-format <fmt> --audio-quality <q> -o "<DownloadDir>/%(title)s.%(ext)s" --newline <url>`.
3. Parsea el porcentaje de stdout (regex `(\d+(?:\.\d+)?)%`) y publica progreso en el hash `downloads` + evento `download` por pub/sub en cada punto porcentual.
4. Captura los últimos ~600 bytes de stderr para enriquecer errores.
5. Al completar: estado `completed`/100, entrada en el hash `catalog` (biblioteca) y append al stream `history`. Al fallar: estado `error` con mensaje.

**Cola y reproducción**:

- La cola vive en Redis (`queue`, array JSON) y el índice en `queue_index`. El Manager mantiene el índice también en memoria (`SetIndex`/`Index`/`ResetIndex`).
- `PlayIndex(ctx, i)` carga la pista i-ésima en mpv (resolviendo el fichero local en el directorio de descargas a partir de los metadatos) y actualiza el índice persistido.
- **`autoAdvance` — el corazón de la reproducción continua**: cuando mpv notifica `end-file` con razón `eof`:
  - **Modo secuencial** (shuffle off): `next = index+1`; si se acabó la lista, **para** (no hay loop).
  - **Modo aleatorio** (shuffle on): elige otra pista al azar de la cola y **nunca para** — reproducción infinita mientras haya cola.
  - Tras `PlayIndex(next)` persiste `queue_index` y publica el evento `queue` con `current_index`, de modo que el frontend y un reinicio ven la realidad.

**`Control(ctx, action, value)`** — punto único de control del reproductor:

| action | efecto |
|---|---|
| `shuffle` | **No toca mpv**: conmuta el modo aleatorio del Manager y lo persiste en Redis (`value >= 0.5` = on) |
| `play` | Si mpv está idle (nada cargado) primero hace `PlayIndex` del índice actual; luego `player.Play()` |
| `pause` / `stop` | Delegado directo a mpv |
| `seek` | `player.Seek(segundos)` |
| `volume` | clamp 0–100 y `player.SetVolume` (el estado real vuelve por `observe_property`) |
| `next` / `prev` | `PlayIndex(index ± 1)` — relativo a la cola del backend |

Antes de cualquier acción que requiera mpv se aplica el arranque perezoso (`!Available() → Start()`).

## 3. API HTTP — `internal/httpapi`

`s.mux` registra estas rutas (prefijo `/api/v1` salvo indicación):

| Ruta | Métodos | Qué hace |
|---|---|---|
| `/api/v1/health` | GET | Healthcheck simple |
| `/api/v1/search?q=&limit=` | GET/POST | Búsqueda en YouTube ejecutada con yt-dlp: `ytsearch<limit>:<q>` + `--dump-single-json --flat-playlist` (limit por defecto 10, tope 50, timeout 30 s). Devuelve `video_id`, `title`, `channel` (fallback `uploader`), `duration`, `thumbnail`, `url`. 503 si no hay yt-dlp |
| `/api/v1/downloads` | GET, POST | GET lista trabajos; POST encola descarga (`wm.Enqueue` → hash + stream). 503 si no hay yt-dlp |
| `/api/v1/downloads/{id}` | GET, DELETE | Estado/progreso de un trabajo; DELETE lo borra del hash |
| `/api/v1/library?type=` | GET | `downloads` (hash catalog), `favorites` o `history` (listas) |
| `/api/v1/favorites` | GET, POST | Lista favoritos; POST añade con `added_at` + evento `favorite` |
| `/api/v1/favorites/{vid}` | DELETE | Elimina por `video_id` (LRem) + evento |
| `/api/v1/history` | GET, POST | Lista historial; POST añade con `played_at` + evento `history` |
| `/api/v1/queue` | GET, PUT | GET devuelve cola+índice; **PUT reemplaza la cola entera** (`SetQueue`) y fija índice |
| `/api/v1/queue/enqueue` | POST | Añade una pista al final de la cola |
| `/api/v1/queue/{index}` | DELETE | Elimina la pista en esa posición |
| `/api/v1/playlists` | GET, POST | GET lista todas con `track_count`; POST crea con id aleatorio + evento `playlist` |
| `/api/v1/playlists/{id}` | GET | Playlist individual con sus pistas. **No existe PUT ni DELETE de la playlist en sí** (no se puede renombrar ni borrar por API) |
| `/api/v1/playlists/{id}/tracks[/{vid}]` | POST, DELETE | POST añade una pista al final; DELETE `/{vid}` la elimina por `video_id`. Ambos publican evento `playlist` |
| `/api/v1/settings` | GET, PUT | GET devuelve settings con defaults (`quality: "0"`, `format: mp3`, `theme: dark`); **PUT mergea** sobre lo existente y publica evento `settings`. Aquí vive `compact_mode` |
| `/api/v1/player/control` | POST | `{action, value}` → `wm.Control` (ver tabla §2.4) |
| `/api/v1/player/state` | GET | Estado del player tras `Sync()`: playing, status, current, position, duration, volume, queue_index, shuffle |
| `/api/v1/events` | GET (SSE) | **Server-Sent Events**: suscripción a `channel:events` y `channel:player`. Cada payload JSON `{event, data}` se reenvía como evento SSE nombrado (`download`, `queue`, `player`, `settings`…); si el payload no es un sobre válido se emite como `message`. Keepalive con comentario `: ping` cada 15 s y cabecera `X-Accel-Buffering: no` |
| `/` | GET | `handleStatic` — sirve el frontend estático desde `FrontendDir` (SPA) |

Decisiones de diseño relevantes:

- **CORS por allowlist**: un middleware envuelve todo el mux; solo refleja el `Origin` si está en `IAVI_ALLOW_ORIGIN` (o `*`), con credenciales, y responde `OPTIONS` con 204 sin llegar al handler.
- **Cuerpos limitados**: `decode` lee como máximo 1 MiB por petición (`io.LimitReader`).
- **El backend no empuja posición por SSE**: los eventos pub/sub son de dominio (cola, descargas, player actions), no telemetría continua. El frontend hace poll ligero de `/player/state` cada 1 s para la barra de progreso.
- **Control único**: todo cambio del reproductor pasa por `Manager.Control`, nunca directamente a mpv desde HTTP, así el arranque perezoso y el modo shuffle se aplican siempre igual.
- **Eventos tras cada mutación**: favorites/history/queue/settings publican en `channel:events` para que todos los clientes SSE se refresquen solos.

## 4. Flujo de reproducción continua (end-to-end)

Secuencia real cuando suena música sin intervención del usuario:

1. El frontend (o un cliente) define la cola con `PUT /api/v1/queue` y arranca con `POST /player/control {action:"play", value:<index>}`.
2. `Manager.Control` arranca mpv si hace falta, `PlayIndex(index)` hace `loadfile` del fichero local y persiste `queue_index`.
3. mpv reproduce; sus `property-change` (time-pos, pause, volume…) actualizan el `State` interno del `Player`.
4. La pista termina → mpv emite `end-file` con `reason=eof` → el Player lo comunica al Manager.
5. `autoAdvance` decide:
   - shuffle **off**: siguiente índice secuencial; fin de lista = stop.
   - shuffle **on**: índice aleatorio distinto; reproducción infinita.
6. `PlayIndex(next)` + persistencia de `queue_index` + evento `queue` por pub/sub.
7. El frontend recibe el evento SSE `queue`/`player` y/o lo ve en su poll de 1 s: sincroniza el marcador del contexto visible y la barra de reproducción.

**Control vía Redis** (resumen del bus):

- **Streams** (fiables, con consumer group): trabajos de descarga — sobreviven a reinicios del daemon.
- **Pub/sub** (efímero): eventos de dominio hacia los clientes SSE; si no hay cliente escuchando, se pierden sin problema porque el estado siempre se puede releer de las claves.
- **Claves/hashes/listas**: fuente de verdad consultable en cualquier momento (cola, índice, shuffle, settings, catálogo, favoritos, historial).

## 5. Frontend — SPA React (`src/`)

### 5.1 Estructura

- `src/api/client.ts` — cliente HTTP tipado: tipos `Track`, `PlayerState`, `DownloadItem`, `Settings`… y funciones `searchTracks`, `fetchQueue`, `setQueue`, `enqueue`, `removeFromQueue`, `playerControl`, `fetchPlayer`, `fetchSettings`, `updateSettings`, playlists, y `openEvents()` que abre el `EventSource` de `/api/v1/events`.
- `src/App.tsx` — shell principal: sidebar con 5 pestañas (`search`, `queue`, `playlists`, `downloads`, `settings`), un `AppContext` compartido y la barra de reproducción fija en el footer.
- Pantallas: `SearchScreen`, `QueueScreen`, `PlaylistsScreen`, `DownloadsScreen`, `SettingsScreen`, cada una recibe el `ctx` completo.

### 5.2 Modelo de contextos de reproducción

La pieza de diseño más importante del frontend. No existe "la" lista de reproducción: existen **contextos** independientes:

- `queue` — la cola virtual persistida en el backend.
- `search` — los resultados de búsqueda visibles.
- `playlist:<id>` — cada playlist abierta.

Cada contexto guarda `{items, index, lastId}` en `playbackContexts` (con `contextsRef` espejo para callbacks). Reglas reales del código:

- **Reproducir** (`playFromContext`): fija el estado del contexto, llama `api.setQueue(items, index)` + `playerControl('play', {value: index})` — es decir, *reemplaza la cola del backend con la lista del contexto* y empieza por el índice elegido. Marca `lastPlayedCtxRef`/`backendCtxRef`.
- **El contexto activo** (`resolveActiveContext`) se resuelve por la pantalla visible: cola si estás en Cola, búsqueda si estás en Búsqueda, la playlist seleccionada si estás en Playlists; si ninguna aplica, el último contexto reproducido.
- **next/prev** (`moveActive`) avanzan **dentro del contexto activo** con wrap-around (`(base+delta+len)%len`), usando `lastId` como ancla si el índice quedó desincronizado. No son los `next`/`prev` del backend: el frontend decide la pista y la impone con `setQueue`+`play`.
- **Encolar** (`enqueue`) solo muta la cola virtual y su contexto; **no reproduce** ni cambia el contexto en reproducción, y solo llama a `api.enqueue` si el backend está reproduciendo precisamente el contexto `queue` (`backendCtxRef.current === 'queue'`). Igual para `removeQueueAt`/`clearQueue`.
- **Hidratación**: al arrancar, el contexto `queue` se siembra una sola vez con `player.queue_index` (o buscando `current.video_id` en la cola), de modo que un reload de página conserva el marcador real.
- Los resultados de búsqueda re-sincronizan el contexto `search` manteniendo `lastId` cuando la lista cambia (nueva página de resultados).

### 5.3 Sincronización con el backend

Tres mecanismos combinados:

1. **Carga inicial**: `refreshPlayer`, `refreshQueue`, `refreshDownloads`, `refreshPlaylists`, `refreshSettings` al montar.
2. **Poll de 1 s** de `refreshPlayer` — el daemon no publica posición por SSE, así la barra de progreso se actualiza con polling ligero.
3. **SSE** (`openEvents`): listeners para `download(s)`, `queue`, `player`, `playlist(s)`, `state` → refrescan player/downloads/playlists (y cola solo si el backend reproduce el contexto `queue`); `settings` → refresca settings. `EventSource` auto-reconecta solo.

### 5.4 Shuffle y barra de reproducción

- El botón 🔀 es un **toggle de modo**, no un salto puntual: `playerControl('shuffle', {value: 1|0})`. Al activarlo, además, el frontend elige una pista aleatoria del contexto activo (distinta de la actual si hay más de una) y empieza a sonar con `playFromContext`; al desactivarlo solo cambia el modo, sin interrumpir lo que suena. A partir de ahí **el backend** decide cada salto al terminar cada pista (§4).
- La barra footer muestra thumbnail/título/channel (con indicador `cargando…` si `status === 'loading'`), controles shuffle/prev/play-pause/next, barra de progreso clicable (`seek` proporcional) y slider de volumen (`volume` 0–100).

### 5.5 Modo compacto

- Persistido en backend: clave `compact_mode` boolean dentro de `/api/v1/settings` (PUT mergeado).
- `App.tsx` carga settings al arranque y aplica la clase `app compact-mode` en el div raíz cuando está activo; `SettingsScreen` tiene el toggle.
- Los estilos viven en `src/compact.css`, importado después de `feature.css` para ganar en cascada.

## 6. Resumen de flujos críticos

| Flujo | Camino |
|---|---|
| Buscar y reproducir | UI → `playFromContext` → `PUT /queue` + `POST /player/control play` → mpv `loadfile` |
| Fin de pista | mpv `end-file eof` → `Manager.autoAdvance` → `PlayIndex` → persistir `queue_index` + evento `queue` → SSE → UI |
| Descargar | `POST /downloads` → hash + `XAdd` stream → worker `XReadGroup` → yt-dlp → progreso por pub/sub → `catalog` + `history` |
| Shuffle | toggle UI → `control shuffle` → flag en memoria + Redis → `autoAdvance` aleatorio infinito |
| Reinicio del daemon | cola, índice, shuffle y settings se rehidratan de Redis; mpv rearranca perezoso al primer control |
