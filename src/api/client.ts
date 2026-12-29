export type Track = {
  video_id: string;
  title: string;
  channel?: string;
  duration?: number;
  thumbnail?: string;
  url?: string;
};

export type PlayerState = {
  playing: boolean;
  status?: string;
  current?: Track | null;
  position?: number;
  duration?: number;
  volume?: number;
  queue_index?: number;
};

export type Download = {
  id: string;
  video_id?: string;
  title?: string;
  channel?: string;
  thumbnail?: string;
  status?: string;
  progress?: number;
  total?: number;
  error?: string;
  created_at?: string;
};

export type Playlist = {
  id: string;
  name: string;
  description?: string;
  track_count?: number;
  tracks?: Track[];
};

export type Settings = Record<string, unknown>;

export type HistoryEntry = Track & { played_at?: string };

export type FavoriteEntry = Track & { added_at?: string };

const BASE = '/api/v1';

function unwrap<T = unknown>(d: unknown): T[] {
  if (Array.isArray(d)) return d as T[];
  if (d && typeof d === 'object') {
    const o = d as Record<string, unknown>;
    const keys = ['results', 'items', 'downloads', 'playlists', 'favorites', 'history', 'queue', 'tracks', 'data'];
    for (const k of keys) {
      if (Array.isArray(o[k])) return o[k] as T[];
    }
  }
  return [];
}

async function request<T = unknown>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`${BASE}${path}`, {
    ...init,
    headers: {
      'Content-Type': 'application/json',
      ...(init?.headers || {})
    }
  });
  if (!res.ok) {
    const text = await res.text().catch(() => '');
    throw new Error(`${res.status} ${res.statusText}${text ? ` - ${text}` : ''}`);
  }
  if (res.status === 204) return undefined as T;
  const ct = res.headers.get('content-type') || '';
  if (!ct.includes('application/json')) return (await res.text()) as unknown as T;
  return (await res.json()) as T;
}

export const api = {
  search: async (q: string): Promise<Track[]> => {
    const d = await request(`/search?q=${encodeURIComponent(q)}`);
    return unwrap<Track>(d);
  },
  queue: async (): Promise<Track[]> => {
    const d = await request('/queue');
    return unwrap<Track>(d);
  },
  setQueue: async (tracks: Track[], currentIndex = 0): Promise<void> => {
    await request('/queue', {
      method: 'PUT',
      body: JSON.stringify({ items: tracks, current_index: currentIndex })
    });
  },
  enqueue: async (track: Track): Promise<void> => {
    await request('/queue/enqueue', { method: 'POST', body: JSON.stringify(track) });
  },
  removeFromQueue: async (index: number): Promise<void> => {
    await request(`/queue/${index}`, { method: 'DELETE' });
  },
  playerState: async (): Promise<PlayerState> => {
    // El daemon responde {status, current_track, position, duration, volume}:
    // se normaliza aqui (unica capa) al modelo que usa la UI.
    const d = (await request<Record<string, unknown>>('/player/state')) || {};
    const status = String(d.status || 'stopped');
    const cur = (d.current ?? d.current_track ?? null) as Track | null;
    const rawIndex = d.queue_index ?? d.current_index;
    return {
      playing: status === 'playing' || status === 'loading',
      status,
      current: cur,
      position: Number(d.position ?? 0),
      duration: Number(d.duration ?? (cur && cur.duration) ?? 0),
      volume: Number(d.volume ?? 100),
      queue_index: rawIndex === undefined || rawIndex === null ? undefined : Number(rawIndex),
    };
  },
  playerControl: async (action: string, payload?: Record<string, unknown>): Promise<void> => {
    await request('/player/control', {
      method: 'POST',
      body: JSON.stringify({ action, ...(payload || {}) })
    });
  },
  library: async (type: string): Promise<Track[]> => {
    const d = await request(`/library?type=${encodeURIComponent(type)}`);
    return unwrap<Track>(d);
  },
  favorites: async (): Promise<FavoriteEntry[]> => {
    const d = await request('/favorites');
    return unwrap<FavoriteEntry>(d);
  },
  addFavorite: async (track: Track): Promise<void> => {
    await request('/favorites', { method: 'POST', body: JSON.stringify(track) });
  },
  removeFavorite: async (videoId: string): Promise<void> => {
    await request(`/favorites/${encodeURIComponent(videoId)}`, { method: 'DELETE' });
  },
  history: async (): Promise<HistoryEntry[]> => {
    const d = await request('/history');
    return unwrap<HistoryEntry>(d);
  },
  addHistory: async (track: Track): Promise<void> => {
    await request('/history', { method: 'POST', body: JSON.stringify(track) });
  },
  playlists: async (): Promise<Playlist[]> => {
    const d = await request('/playlists');
    return unwrap<Playlist>(d);
  },
  createPlaylist: async (name: string, description?: string): Promise<Playlist> => {
    return await request<Playlist>('/playlists', {
      method: 'POST',
      body: JSON.stringify({ name, description })
    });
  },
  playlist: async (id: string): Promise<Playlist> => {
    return await request<Playlist>(`/playlists/${encodeURIComponent(id)}`);
  },
  addTrackToPlaylist: async (id: string, track: Track): Promise<void> => {
    await request(`/playlists/${encodeURIComponent(id)}/tracks`, {
      method: 'POST',
      body: JSON.stringify(track)
    });
  },
  removeTrackFromPlaylist: async (id: string, videoId: string): Promise<void> => {
    await request(`/playlists/${encodeURIComponent(id)}/tracks/${encodeURIComponent(videoId)}`, {
      method: 'DELETE'
    });
  },
  downloads: async (): Promise<Download[]> => {
    const d = await request('/downloads');
    return unwrap<Download>(d);
  },
  createDownload: async (payload: { url?: string; video_id?: string; title?: string }): Promise<Download> => {
    return await request<Download>('/downloads', {
      method: 'POST',
      body: JSON.stringify(payload)
    });
  },
  download: async (id: string): Promise<Download> => {
    return await request<Download>(`/downloads/${encodeURIComponent(id)}`);
  },
  deleteDownload: async (id: string): Promise<void> => {
    await request(`/downloads/${encodeURIComponent(id)}`, { method: 'DELETE' });
  },
  settings: async (): Promise<Settings> => {
    const d = await request<Settings>('/settings');
    return d || {};
  },
  updateSettings: async (s: Settings): Promise<Settings> => {
    return await request<Settings>('/settings', { method: 'PUT', body: JSON.stringify(s) });
  }
};

export function openEvents(): EventSource {
  return new EventSource(`${BASE}/events`);
}
