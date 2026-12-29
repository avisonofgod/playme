import { useEffect, useState } from 'react';
import { api, type Playlist, type Track } from '../api/client';
import type { AppContext } from '../App';
import { fmtTime } from '../App';

export default function PlaylistsScreen({ ctx }: { ctx: AppContext }) {
  const [selected, setSelected] = useState<Playlist | null>(null);
  const [name, setName] = useState('');
  const [err, setErr] = useState<string | null>(null);
  const [playing, setPlaying] = useState(false);

  async function open(id: string) {
    try { setSelected(await api.playlist(id)); } catch (e) { setErr(String(e)); }
  }

  async function playPlaylist(pl: Playlist, startIndex = 0) {
    const tracks = pl.tracks || [];
    if (tracks.length === 0 || playing) return;
    setPlaying(true);
    setErr(null);
    try {
      await api.setQueue(tracks, startIndex);
      await api.playerControl('play', { value: startIndex });
      await Promise.all([ctx.refreshQueue(), ctx.refreshPlayer()]);
    } catch (e) {
      setErr(String(e));
    } finally {
      setPlaying(false);
    }
  }

  async function create(e: React.FormEvent) {
    e.preventDefault();
    if (!name.trim()) return;
    try {
      await api.createPlaylist(name.trim());
      setName('');
      await ctx.refreshPlaylists();
    } catch (e) { setErr(String(e)); }
  }

  async function removeTrack(pl: Playlist, videoId: string) {
    try {
      await api.removeTrackFromPlaylist(pl.id, videoId);
      setSelected(await api.playlist(pl.id));
    } catch (e) { setErr(String(e)); }
  }

  useEffect(() => {
    if (selected) {
      api.playlist(selected.id).then(setSelected).catch(() => {});
    }
  }, [ctx.playlists]);

  return (
    <section className="screen">
      <h1>Playlists</h1>
      <form className="search-form" onSubmit={create}>
        <input value={name} onChange={e => setName(e.target.value)} placeholder="Nombre de playlist" />
        <button type="submit">Crear</button>
      </form>
      {err && <div className="error-banner">{err}</div>}
      <div className="playlists-layout">
        <div className="playlist-list">
          {ctx.playlists.map(p => (
            <button key={p.id} className={selected?.id === p.id ? 'playlist-item active' : 'playlist-item'} onClick={() => open(p.id)}>
              <div className="playlist-name">{p.name}</div>
              <div className="playlist-count">{p.track_count ?? p.tracks?.length ?? 0} pistas</div>
            </button>
          ))}
          {ctx.playlists.length === 0 && <div className="empty">Sin playlists</div>}
        </div>
        <div className="playlist-detail">
          {selected ? (
            <>
              <h2>{selected.name}</h2>
              {selected.description && <p>{selected.description}</p>}
              <div className="playlist-player">
                <div>
                  <strong>Reproductor de playlist</strong>
                  <span>{(selected.tracks || []).length} pistas · {selected.name}</span>
                </div>
                <button
                  className="play-playlist-btn"
                  disabled={(selected.tracks || []).length === 0 || playing}
                  onClick={() => void playPlaylist(selected, 0)}
                >
                  ▶ Reproducir playlist
                </button>
              </div>
              <div className="track-list">
                {(selected.tracks || []).map((t: Track, i: number) => (
                  <div key={`${t.video_id}-${i}`} className="track-row">
                    {t.thumbnail && <img src={t.thumbnail} alt="" className="track-thumb" />}
                    <div className="track-meta">
                      <div className="track-title">{t.title}</div>
                      <div className="track-channel">{t.channel || ''}</div>
                    </div>
                    <div className="track-duration">{fmtTime(t.duration || 0)}</div>
                    <div className="track-actions">
                      <button title="Reproducir playlist desde aquí" disabled={playing} onClick={() => void playPlaylist(selected, i)}>▶</button>
                      <button onClick={() => ctx.enqueue(t)}>Encolar</button>
                      <button onClick={() => removeTrack(selected, t.video_id)}>✕</button>
                    </div>
                  </div>
                ))}
                {(selected.tracks || []).length === 0 && <div className="empty">Playlist vacía</div>}
              </div>
            </>
          ) : <div className="empty">Selecciona una playlist</div>}
        </div>
      </div>
    </section>
  );
}
