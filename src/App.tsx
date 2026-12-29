import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { api, openEvents, type Download, type PlayerState, type Playlist, type Track } from './api/client';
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

export type AppContext = {
  player: PlayerState;
  queue: Track[];
  downloads: Download[];
  playlists: Playlist[];
  refreshPlayer: () => Promise<void>;
  refreshQueue: () => Promise<void>;
  refreshDownloads: () => Promise<void>;
  refreshPlaylists: () => Promise<void>;
  enqueue: (t: Track) => Promise<void>;
  playNow: (t: Track) => Promise<void>;
  control: (action: string, payload?: Record<string, unknown>) => Promise<void>;
  shuffleQueue: () => Promise<void>;
  search: SearchState;
  setSearchQuery: (query: string) => void;
  performSearch: () => Promise<void>;
  goToSearchPage: (page: number) => Promise<void>;
};

export default function App() {
  const [tab, setTab] = useState<Tab>('search');
  const [player, setPlayer] = useState<PlayerState>({ playing: false, current: null, volume: 100 });
  const [queue, setQueue] = useState<Track[]>([]);
  const [downloads, setDownloads] = useState<Download[]>([]);
  const [playlists, setPlaylists] = useState<Playlist[]>([]);
  const [search, setSearch] = useState<SearchState>({
    query: '',
    results: [],
    page: 0,
    loading: false,
    error: null,
    exhausted: false,
  });
  const [error, setError] = useState<string | null>(null);
  const [shuffleOk, setShuffleOk] = useState(false);
  const esRef = useRef<EventSource | null>(null);

  const refreshPlayer = useCallback(async () => {
    try { setPlayer(await api.playerState()); } catch (e) { setError(String(e)); }
  }, []);
  const refreshQueue = useCallback(async () => {
    try { setQueue(await api.queue()); } catch (e) { setError(String(e)); }
  }, []);
  const refreshDownloads = useCallback(async () => {
    try { setDownloads(await api.downloads()); } catch (e) { setError(String(e)); }
  }, []);
  const refreshPlaylists = useCallback(async () => {
    try { setPlaylists(await api.playlists()); } catch (e) { setError(String(e)); }
  }, []);

  const setSearchQuery = useCallback((query: string) => {
    setSearch(s => ({ ...s, query }));
  }, []);

  const performSearch = useCallback(async () => {
    const q = search.query.trim();
    if (!q || search.loading) return;
    setSearch(s => ({ ...s, loading: true, error: null }));
    try {
      const results = await api.search(q, 10);
      setSearch(s => ({
        ...s,
        results,
        page: 0,
        loading: false,
        error: null,
        exhausted: results.length < 10,
      }));
    } catch (e) {
      setSearch(s => ({ ...s, loading: false, error: String(e) }));
    }
  }, [search.query, search.loading]);

  const goToSearchPage = useCallback(async (targetPage: number) => {
    const q = search.query.trim();
    if (!q || targetPage < 0 || targetPage === search.page || search.loading) return;
    const start = targetPage * 10;
    const needed = start + 10;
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

  const enqueue = useCallback(async (t: Track) => {
    try { await api.enqueue(t); await refreshQueue(); } catch (e) { setError(String(e)); }
  }, [refreshQueue]);

  // reproduce una pista inmediatamente: la encola y salta el indice a su
  // posicion (la ultima). value se envia siempre, incluso 0, para que sea
  // explicito y no dependa del indice guardado en redis.
  const playNow = useCallback(async (t: Track) => {
    try {
      await api.enqueue(t);
      const q = await api.queue();
      await api.playerControl('play', { value: q.length - 1 });
      await Promise.all([refreshQueue(), refreshPlayer()]);
    } catch (e) { setError(String(e)); }
  }, [refreshQueue, refreshPlayer]);

  const control = useCallback(async (action: string, payload?: Record<string, unknown>) => {
    try { await api.playerControl(action, payload); await refreshPlayer(); } catch (e) { setError(String(e)); }
  }, [refreshPlayer]);

  // Barajado puntual de la cola. El backend no tiene modo shuffle persistente;
  // aqui se permutan los items y current_index apunta a la misma pista que
  // estaba sonando para que mpv continue sin reiniciarse.
  const shuffleQueue = useCallback(async () => {
    if (queue.length < 2) return;
    try {
      const backendIndex = player.queue_index;
      const currentFallback = player.current?.video_id
        ? queue.findIndex(t => t.video_id === player.current?.video_id)
        : -1;
      const oldIndex = backendIndex !== undefined && backendIndex >= 0 && backendIndex < queue.length
        ? backendIndex
        : (currentFallback >= 0 ? currentFallback : 0);
      const current = queue[oldIndex];
      const shuffled = [...queue];
      for (let i = shuffled.length - 1; i > 0; i--) {
        const j = Math.floor(Math.random() * (i + 1));
        [shuffled[i], shuffled[j]] = [shuffled[j], shuffled[i]];
      }
      let newIndex = shuffled.indexOf(current);
      if (newIndex < 0 && player.current?.video_id) {
        newIndex = shuffled.findIndex(t => t.video_id === player.current?.video_id);
      }
      if (newIndex < 0) newIndex = 0;
      await api.setQueue(shuffled, newIndex);
      await Promise.all([refreshQueue(), refreshPlayer()]);
      setShuffleOk(true);
      window.setTimeout(() => setShuffleOk(false), 1500);
    } catch (e) { setError(String(e)); }
  }, [queue, player, refreshQueue, refreshPlayer]);

  useEffect(() => {
    refreshPlayer();
    refreshQueue();
    refreshDownloads();
    refreshPlaylists();
  }, [refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists]);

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
      refreshQueue();
      refreshDownloads();
      refreshPlaylists();
    };
    es.addEventListener('download', onAny);
    es.addEventListener('downloads', onAny);
    es.addEventListener('queue', onAny);
    es.addEventListener('player', onAny);
    es.addEventListener('playlist', onAny);
    es.addEventListener('playlists', onAny);
    es.addEventListener('state', onAny);
    es.onmessage = onAny;
    es.onerror = () => { /* EventSource auto-reconnects */ };
    return () => {
      es.close();
      esRef.current = null;
    };
  }, [refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists]);

  const ctx = useMemo<AppContext>(() => ({
    player, queue, downloads, playlists,
    refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists,
    enqueue, playNow, control, shuffleQueue,
    search, setSearchQuery, performSearch, goToSearchPage
  }), [player, queue, downloads, playlists, refreshPlayer, refreshQueue, refreshDownloads, refreshPlaylists, enqueue, playNow, control, shuffleQueue, search, setSearchQuery, performSearch, goToSearchPage]);

  const tabs: { id: Tab; label: string }[] = [
    { id: 'search', label: 'Búsqueda' },
    { id: 'queue', label: 'Cola' },
    { id: 'playlists', label: 'Playlists' },
    { id: 'downloads', label: 'Descargas' },
    { id: 'settings', label: 'Ajustes' }
  ];

  return (
    <div className="app">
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
          <button className={shuffleOk ? 'shuffle-btn active' : 'shuffle-btn'} title="Barajar cola" onClick={shuffleQueue} disabled={queue.length < 2}>🔀</button>
          <button onClick={() => control('prev')}>⏮</button>
          <button onClick={() => control(player.playing ? 'pause' : 'play')}>{player.playing ? '⏸' : '▶'}</button>
          <button onClick={() => control('next')}>⏭</button>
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
