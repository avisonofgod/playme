import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { api, openEvents, type Download, type PlayerState, type Playlist, type Settings, type Track } from './api/client';
import SearchScreen from './screens/SearchScreen';
import QueueScreen from './screens/QueueScreen';
import PlaylistsScreen from './screens/PlaylistsScreen';
import DownloadsScreen from './screens/DownloadsScreen';
import SettingsScreen from './screens/SettingsScreen';

export type Tab = 'search' | 'queue' | 'playlists' | 'downloads' | 'settings';

export const SEARCH_PAGE_SIZE = 10;

export type SearchState = {
  query: string;
  results: Track[];
  page: number;
  loading: boolean;
  error: string | null;
  exhausted: boolean;
};

export type PlaybackContextState = {
  items: Track[];
  index: number;
  lastId: string | null;
};

export type PlaybackContextMap = Record<string, PlaybackContextState>;

export type AppContext = {
  player: PlayerState;
  queue: Track[];
  downloads: Download[];
  playlists: Playlist[];
  settings: Settings;
  compactMode: boolean;
  playbackContexts: PlaybackContextMap;
  activePlaybackContextId: string;
  refreshPlayer: () => Promise<void>;
  refreshQueue: () => Promise<void>;
  refreshDownloads: () => Promise<void>;
  refreshPlaylists: () => Promise<void>;
  updateSettings: (patch: Settings) => Promise<Settings>;
  enqueue: (t: Track) => Promise<void>;
  removeQueueAt: (index: number) => Promise<void>;
  clearQueue: () => Promise<void>;
  playFromContext: (ctxId: string, items: Track[], index: number) => Promise<void>;
  moveActive: (delta: number) => Promise<void>;
  shuffleActive: () => Promise<void>;
  control: (action: string, payload?: Record<string, unknown>) => Promise<void>;
  selectPlaylistContext: (id: string | null, tracks?: Track[]) => void;
  search: SearchState;
  setSearchQuery: (query: string) => void;
  performSearch: () => Promise<void>;
  goToSearchPage: (page: number) => Promise<void>;
};

function sameTrackList(a: Track[], b: Track[]): boolean {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i]?.video_id !== b[i]?.video_id) return false;
  }
  return true;
}

function clampIndex(index: number, length: number): number {
  if (length <= 0) return -1;
  if (index < 0) return -1;
  return Math.min(index, length - 1);
}

export default function App() {
  const [tab, setTab] = useState<Tab>('search');
  const [player, setPlayer] = useState<PlayerState>({ playing: false, current: null, volume: 100 });
  const [queue, setQueue] = useState<Track[]>([]);
  const [downloads, setDownloads] = useState<Download[]>([]);
  const [playlists, setPlaylists] = useState<Playlist[]>([]);
  const [settings, setSettings] = useState<Settings>({});
  const [playbackContexts, setPlaybackContexts] = useState<PlaybackContextMap>({});
  const [lastPlayedCtxId, setLastPlayedCtxId] = useState<string | null>(null);
  const [selectedPlaylistId, setSelectedPlaylistId] = useState<string | null>(null);
  const [search, setSearch] = useState<SearchState>({
    query: '',
    results: [],
    page: 0,
    loading: false,
    error: null,
    exhausted: false,
  });
  const [error, setError] = useState<string | null>(null);

  const esRef = useRef<EventSource | null>(null);
  const contextsRef = useRef<PlaybackContextMap>({});
  const queueRef = useRef<Track[]>([]);
  const playerRef = useRef<PlayerState>(player);
  const tabRef = useRef<Tab>(tab);
  const selectedPlaylistRef = useRef<string | null>(null);
  const lastPlayedCtxRef = useRef<string | null>(null);
  const backendCtxRef = useRef<string>('queue');
  const queueLoadedRef = useRef(false);
  const queueHydratedRef = useRef(false);
  const playbackBusyRef = useRef(false);

  useEffect(() => { contextsRef.current = playbackContexts; }, [playbackContexts]);
  useEffect(() => { queueRef.current = queue; }, [queue]);
  useEffect(() => { playerRef.current = player; }, [player]);
  useEffect(() => { tabRef.current = tab; }, [tab]);
  useEffect(() => { selectedPlaylistRef.current = selectedPlaylistId; }, [selectedPlaylistId]);
  useEffect(() => { lastPlayedCtxRef.current = lastPlayedCtxId; }, [lastPlayedCtxId]);

  const setContextState = useCallback((ctxId: string, state: PlaybackContextState) => {
    setPlaybackContexts(prev => {
      const next = { ...prev, [ctxId]: state };
      contextsRef.current = next;
      return next;
    });
  }, []);

  const refreshPlayer = useCallback(async () => {
    try {
      const st = await api.playerState();
      setPlayer(st);
      // Cuando el backend avanza solo (fin de pista o modo aleatorio), el
      // marcador del contexto que esta sonando debe seguirlo: la cola del
      // backend espeja ese contexto.
      const ctxId = backendCtxRef.current;
      const cur = contextsRef.current[ctxId];
      const vid = st?.current?.video_id;
      if (cur && vid && cur.lastId !== vid) {
        let idx = cur.items.findIndex(t => t.video_id === vid);
        if (idx < 0 && typeof st.queue_index === 'number' && cur.items[st.queue_index]?.video_id === vid) {
          idx = st.queue_index;
        }
        if (idx >= 0) {
          setContextState(ctxId, { items: cur.items, index: idx, lastId: vid });
        }
      }
    } catch (e) { setError(String(e)); }
  }, [setContextState]);

  // La cola visible es un contexto virtual propio. Solo se vuelve a leer del
  // backend cuando el backend está espejando ese contexto; si no, un PUT de una
  // playlist o búsqueda no debe destruir la cola del usuario.
  const refreshQueue = useCallback(async () => {
    try {
      const q = await api.queue();
      queueLoadedRef.current = true;
      queueRef.current = q;
      setQueue(q);
    } catch (e) { setError(String(e)); }
  }, []);

  const refreshDownloads = useCallback(async () => {
    try { setDownloads(await api.downloads()); } catch (e) { setError(String(e)); }
  }, []);
  const refreshPlaylists = useCallback(async () => {
    try { setPlaylists(await api.playlists()); } catch (e) { setError(String(e)); }
  }, []);

  const refreshSettings = useCallback(async () => {
    try { setSettings(await api.settings()); } catch (e) { setError(String(e)); }
  }, []);

  const updateSettings = useCallback(async (patch: Settings) => {
    const updated = await api.updateSettings(patch);
    setSettings(updated);
    return updated;
  }, []);

  const compactMode = settings.compact_mode === true || settings.compact_mode === 'true';

  const setSearchQuery = useCallback((query: string) => {
    setSearch(s => ({ ...s, query }));
  }, []);

  const performSearch = useCallback(async () => {
    const q = search.query.trim();
    if (!q || search.loading) return;
    setSearch(s => ({ ...s, loading: true, error: null }));
    try {
      const results = await api.search(q, SEARCH_PAGE_SIZE);
      setSearch(s => ({
        ...s,
        results,
        page: 0,
        loading: false,
        error: null,
        exhausted: results.length < SEARCH_PAGE_SIZE,
      }));
    } catch (e) {
      setSearch(s => ({ ...s, loading: false, error: String(e) }));
    }
  }, [search.query, search.loading]);

  const goToSearchPage = useCallback(async (targetPage: number) => {
    const q = search.query.trim();
    if (!q || targetPage < 0 || targetPage === search.page || search.loading) return;
    const start = targetPage * SEARCH_PAGE_SIZE;
    const needed = start + SEARCH_PAGE_SIZE;
    const hasTargetRows = search.results.length > start;

    if (search.exhausted) {
      if (hasTargetRows) setSearch(s => ({ ...s, page: targetPage }));
      return;
    }
    if (search.results.length >= needed) {
      setSearch(s => ({ ...s, page: targetPage }));
      return;
    }

    setSearch(s => ({ ...s, loading: true, error: null }));
    try {
      const results = await api.search(q, needed);
      const exhausted = results.length < needed;
      setSearch(s => ({
        ...s,
        results,
        page: results.length > start ? targetPage : s.page,
        loading: false,
        error: null,
        exhausted,
      }));
    } catch (e) {
      setSearch(s => ({ ...s, loading: false, error: String(e) }));
    }
  }, [search]);

  const visibleSearchResults = useMemo(() => {
    const start = search.page * SEARCH_PAGE_SIZE;
    return search.results.slice(start, start + SEARCH_PAGE_SIZE);
  }, [search.results, search.page]);
  const visibleSearchRef = useRef<Track[]>(visibleSearchResults);
  useEffect(() => { visibleSearchRef.current = visibleSearchResults; }, [visibleSearchResults]);

  // El contexto de búsqueda representa los resultados actualmente visibles.
  // Si cambia la página o la query se reinicia su orden, conservando lastId.
  useEffect(() => {
    setPlaybackContexts(prev => {
      const cur = prev.search;
      if (!cur) {
        if (visibleSearchResults.length === 0) return prev;
        const next = {
          ...prev,
          search: { items: visibleSearchResults, index: -1, lastId: null },
        };
        contextsRef.current = next;
        return next;
      }
      if (sameTrackList(cur.items, visibleSearchResults)) return prev;
      const idx = cur.lastId ? visibleSearchResults.findIndex(t => t.video_id === cur.lastId) : -1;
      const next = {
        ...prev,
        search: { items: visibleSearchResults, index: idx, lastId: cur.lastId },
      };
      contextsRef.current = next;
      return next;
    });
  }, [visibleSearchResults]);

  // Hidrata la cola virtual una sola vez con la posición real del player.
  useEffect(() => {
    if (queueHydratedRef.current || !queueLoadedRef.current) return;
    queueHydratedRef.current = true;
    let idx = -1;
    if (player.queue_index !== undefined && player.queue_index >= 0 && player.queue_index < queue.length) {
      idx = player.queue_index;
    } else if (player.current?.video_id) {
      idx = queue.findIndex(t => t.video_id === player.current?.video_id);
    }
    setContextState('queue', {
      items: queue,
      index: idx,
      lastId: player.current?.video_id ?? (idx >= 0 ? queue[idx]?.video_id ?? null : null),
    });
  }, [player, queue, setContextState]);

  // Mantiene el estado del contexto de cola alineado con la cola virtual.
  useEffect(() => {
    if (!queueLoadedRef.current) return;
    setPlaybackContexts(prev => {
      const cur = prev.queue;
      if (cur && sameTrackList(cur.items, queue)) return prev;
      const next = {
        ...prev,
        queue: {
          items: queue,
          index: clampIndex(cur?.index ?? -1, queue.length),
          lastId: cur?.lastId ?? null,
        },
      };
      contextsRef.current = next;
      return next;
    });
  }, [queue]);

  const resolveActiveContext = useCallback((): { ctxId: string; items: Track[]; state?: PlaybackContextState } => {
    let ctxId: string | null = null;
    if (tabRef.current === 'queue') ctxId = 'queue';
    else if (tabRef.current === 'search') ctxId = 'search';
    else if (tabRef.current === 'playlists' && selectedPlaylistRef.current) {
      ctxId = `playlist:${selectedPlaylistRef.current}`;
    }
    if (!ctxId) ctxId = lastPlayedCtxRef.current || 'queue';

    const state = contextsRef.current[ctxId];
    let items = state?.items ?? [];
    if (ctxId === 'queue') items = queueRef.current;
    if (ctxId === 'search' && items.length === 0) items = visibleSearchRef.current;
    return { ctxId, items, state };
  }, []);

  const playFromContext = useCallback(async (ctxId: string, items: Track[], index: number) => {
    if (playbackBusyRef.current) return;
    const clean = items.filter(t => !!t?.video_id);
    if (index < 0 || index >= clean.length) return;
    playbackBusyRef.current = true;
    setError(null);
    try {
      const track = clean[index];
      setContextState(ctxId, { items: clean, index, lastId: track.video_id });
      lastPlayedCtxRef.current = ctxId;
      setLastPlayedCtxId(ctxId);
      backendCtxRef.current = ctxId;
      await api.setQueue(clean, index);
      await api.playerControl('play', { value: index });
      if (ctxId === 'queue') {
        queueRef.current = clean;
        setQueue(clean);
      }
      await refreshPlayer();
    } catch (e) {
      setError(String(e));
    } finally {
      playbackBusyRef.current = false;
    }
  }, [refreshPlayer, setContextState]);

  const moveActive = useCallback(async (delta: number) => {
    const { ctxId, items, state } = resolveActiveContext();
    if (items.length === 0) return;
    let base = state?.index ?? -1;
    if (state?.lastId) {
      const byLastId = items.findIndex(t => t.video_id === state.lastId);
      if (byLastId >= 0 && (base < 0 || items[base]?.video_id !== state.lastId)) base = byLastId;
    }
    if (base < 0 || base >= items.length) {
      base = delta > 0 ? -1 : 0;
    }
    const target = base < 0
      ? 0
      : (base + delta + items.length) % items.length;
    await playFromContext(ctxId, items, target);
  }, [playFromContext, resolveActiveContext]);

  // Modo aleatorio persistente (el backend decide los saltos al terminar cada
  // pista). Al activarlo empieza a sonar automaticamente una cancion aleatoria
  // del contexto activo, distinta de la actual si hay mas de una; al
  // desactivarlo solo cambia el modo, sin interrumpir lo que suena.
  const shuffleActive = useCallback(async () => {
    const turningOn = !playerRef.current?.shuffle;
    try {
      await api.playerControl('shuffle', { value: turningOn ? 1 : 0 });
      if (turningOn) {
        const { ctxId, items } = resolveActiveContext();
        const clean = items.filter(t => !!t?.video_id);
        if (clean.length > 0) {
          const currentVid = playerRef.current?.current?.video_id;
          const pool = clean.length > 1 ? clean.filter(t => t.video_id !== currentVid) : clean;
          const pick = pool[Math.floor(Math.random() * pool.length)];
          const rnd = clean.findIndex(t => t.video_id === pick.video_id);
          await playFromContext(ctxId, clean, rnd);
          return;
        }
      }
      await refreshPlayer();
    } catch (e) { setError(String(e)); }
  }, [playFromContext, refreshPlayer, resolveActiveContext]);

  // Encolar solo muta la cola virtual. No reproduce, no cambia lastPlayedCtx y
  // no toca el backend si éste está reproduciendo otro contexto.
  const enqueue = useCallback(async (t: Track) => {
    try {
      const nextItems = [...queueRef.current, t];
      queueRef.current = nextItems;
      setQueue(nextItems);
      const cur = contextsRef.current.queue;
      setContextState('queue', {
        items: nextItems,
        index: clampIndex(cur?.index ?? -1, nextItems.length),
        lastId: cur?.lastId ?? null,
      });
      if (backendCtxRef.current === 'queue') await api.enqueue(t);
    } catch (e) { setError(String(e)); }
  }, [setContextState]);

  const removeQueueAt = useCallback(async (index: number) => {
    const old = queueRef.current;
    if (index < 0 || index >= old.length) return;
    try {
      const nextItems = old.filter((_, i) => i !== index);
      queueRef.current = nextItems;
      setQueue(nextItems);
      const cur = contextsRef.current.queue;
      let idx = cur?.index ?? -1;
      if (idx === index) idx = index >= nextItems.length ? nextItems.length - 1 : index;
      else if (index < idx) idx -= 1;
      setContextState('queue', {
        items: nextItems,
        index: clampIndex(idx, nextItems.length),
        lastId: cur?.lastId ?? null,
      });
      if (backendCtxRef.current === 'queue') await api.removeFromQueue(index);
    } catch (e) { setError(String(e)); }
  }, [setContextState]);

  const clearQueue = useCallback(async () => {
    try {
      queueRef.current = [];
      setQueue([]);
      setContextState('queue', { items: [], index: -1, lastId: null });
      if (backendCtxRef.current === 'queue') await api.setQueue([], 0);
    } catch (e) { setError(String(e)); }
  }, [setContextState]);

  const control = useCallback(async (action: string, payload?: Record<string, unknown>) => {
    try { await api.playerControl(action, payload); await refreshPlayer(); } catch (e) { setError(String(e)); }
  }, [refreshPlayer]);

  const selectPlaylistContext = useCallback((id: string | null, tracks?: Track[]) => {
    selectedPlaylistRef.current = id;
    setSelectedPlaylistId(id);
    if (!id || !tracks) return;
    const ctxId = `playlist:${id}`;
    const cur = contextsRef.current[ctxId];
    if (cur && sameTrackList(cur.items, tracks)) return;
    const idx = cur?.lastId ? tracks.findIndex(t => t.video_id === cur.lastId) : -1;
    setContextState(ctxId, {
      items: tracks,
      index: idx,
      lastId: cur?.lastId ?? null,
    });
  }, [setContextState]);

  useEffect(() => {
    refreshPlayer();
    refreshQueue();
    refreshDownloads();
    refreshPlaylists();
    refreshSettings();
  }, [refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists, refreshSettings]);

  // progreso en vivo: el daemon no publica position por SSE, asi que la barra
  // y el tiempo se refrescan con un poll ligero mientras hay algo sonando.
  useEffect(() => {
    const id = window.setInterval(() => { refreshPlayer(); }, 1000);
    return () => window.clearInterval(id);
  }, [refreshPlayer]);

  useEffect(() => {
    const es = openEvents();
    esRef.current = es;
    const onAny = () => {
      refreshPlayer();
      refreshDownloads();
      refreshPlaylists();
      if (backendCtxRef.current === 'queue') refreshQueue();
    };
    es.addEventListener('download', onAny);
    es.addEventListener('downloads', onAny);
    es.addEventListener('queue', onAny);
    es.addEventListener('player', onAny);
    es.addEventListener('playlist', onAny);
    es.addEventListener('playlists', onAny);
    es.addEventListener('state', onAny);
    es.addEventListener('settings', () => { void refreshSettings(); });
    es.onmessage = onAny;
    es.onerror = () => { /* EventSource auto-reconnects */ };
    return () => {
      es.close();
      esRef.current = null;
    };
  }, [refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists, refreshSettings]);

  const screenContextId = tab === 'queue'
    ? 'queue'
    : tab === 'search'
      ? 'search'
      : tab === 'playlists' && selectedPlaylistId
        ? `playlist:${selectedPlaylistId}`
        : null;
  const activePlaybackContextId = screenContextId ?? lastPlayedCtxId ?? 'queue';
  const activeItems = activePlaybackContextId === 'queue'
    ? queue
    : playbackContexts[activePlaybackContextId]?.items
      ?? (activePlaybackContextId === 'search' ? visibleSearchResults : []);

  const ctx = useMemo<AppContext>(() => ({
    player, queue, downloads, playlists, settings, compactMode,
    playbackContexts, activePlaybackContextId,
    refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists, updateSettings,
    enqueue, removeQueueAt, clearQueue, playFromContext, moveActive, shuffleActive, control,
    selectPlaylistContext,
    search, setSearchQuery, performSearch, goToSearchPage
  }), [
    player, queue, downloads, playlists, settings, compactMode, playbackContexts, activePlaybackContextId,
    refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists, updateSettings,
    enqueue, removeQueueAt, clearQueue, playFromContext, moveActive, shuffleActive, control,
    selectPlaylistContext, search, setSearchQuery, performSearch, goToSearchPage
  ]);

  const tabs: { id: Tab; label: string }[] = [
    { id: 'search', label: 'Búsqueda' },
    { id: 'queue', label: 'Cola' },
    { id: 'playlists', label: 'Playlists' },
    { id: 'downloads', label: 'Descargas' },
    { id: 'settings', label: 'Ajustes' }
  ];

  return (
    <div className={compactMode ? 'app compact-mode' : 'app'}>
      <aside className="sidebar">
        <div className="brand">Playme</div>
        <nav>
          {tabs.map(t => (
            <button
              key={t.id}
              className={tab === t.id ? 'nav-btn active' : 'nav-btn'}
              onClick={() => setTab(t.id)}
            >
              {t.label}
            </button>
          ))}
        </nav>
      </aside>
      <main className="main">
        {error && <div className="error-banner" onClick={() => setError(null)}>{error}</div>}
        {tab === 'search' && <SearchScreen ctx={ctx} />}
        {tab === 'queue' && <QueueScreen ctx={ctx} />}
        {tab === 'playlists' && <PlaylistsScreen ctx={ctx} />}
        {tab === 'downloads' && <DownloadsScreen ctx={ctx} />}
        {tab === 'settings' && <SettingsScreen ctx={ctx} />}
      </main>
      <footer className="player-bar">
        <div className="player-info">
          {player.current?.thumbnail && <img src={player.current.thumbnail} alt="" className="player-thumb" />}
          <div>
            <div className="player-title">{player.current?.title || 'Sin reproducción'}</div>
            <div className="player-channel">{player.current?.channel || ''}{player.status === 'loading' ? ' · cargando…' : ''}</div>
          </div>
        </div>
        <div className="player-controls">
          <button
            className={player.shuffle ? 'shuffle-btn active' : 'shuffle-btn'}
            title={player.shuffle
              ? 'Modo aleatorio activo: pulsa para desactivarlo'
              : `Activar modo aleatorio (${activePlaybackContextId})`}
            onClick={shuffleActive}
          >🔀</button>
          <button title="Anterior en el contexto activo" onClick={() => void moveActive(-1)} disabled={activeItems.length === 0}>⏮</button>
          <button onClick={() => control(player.playing ? 'pause' : 'play')}>{player.playing ? '⏸' : '▶'}</button>
          <button title="Siguiente en el contexto activo" onClick={() => void moveActive(1)} disabled={activeItems.length === 0}>⏭</button>
        </div>
        <div className="player-progress">
          <span>{fmtTime(player.position || 0)}</span>
          <div
            className="progress"
            onClick={(e) => {
              const el = e.currentTarget;
              const r = el.getBoundingClientRect();
              const total = player.duration || player.current?.duration || 0;
              if (!total || r.width <= 0) return;
              const pct = Math.min(1, Math.max(0, (e.clientX - r.left) / r.width));
              control('seek', { value: pct * total });
            }}
          >
            <div className="progress-fill" style={{ width: `${progressPct(player)}%` }} />
          </div>
          <span>{fmtTime(player.duration || player.current?.duration || 0)}</span>
        </div>
        <div className="player-volume">
          <span>🔊</span>
          <input
            type="range"
            min={0}
            max={100}
            value={Math.round(player.volume ?? 100)}
            onChange={(e) => control('volume', { value: Number(e.target.value) })}
          />
        </div>
      </footer>
    </div>
  );
}

export function fmtTime(s: number): string {
  if (!s || !isFinite(s)) return '0:00';
  const m = Math.floor(s / 60);
  const sec = Math.floor(s % 60);
  return `${m}:${sec.toString().padStart(2, '0')}`;
}

function progressPct(p: PlayerState): number {
  const d = p.duration || p.current?.duration || 0;
  if (!d) return 0;
  return Math.min(100, Math.max(0, ((p.position || 0) / d) * 100));
}
