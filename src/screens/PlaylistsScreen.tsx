import { useEffect, useState } from 'react';
import { api, type Playlist, type Track } from '../api/client';
import type { AppContext } from '../App';
import { fmtTime } from '../App';

export default function PlaylistsScreen({ ctx }: { ctx: AppContext }) {
  const [selected, setSelected] = useState<Playlist | null>(null);
  const [name, setName] = useState('');
  const [err, setErr] = useState<string | null>(null);

  async function open(id: string) {
    try {
      const pl = await api.playlist(id);
      setSelected(pl);
      ctx.selectPlaylistContext(pl.id, pl.tracks || []);
    } catch (e) { setErr(String(e)); }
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
      const fresh = await api.playlist(pl.id);
      setSelected(fresh);
      ctx.selectPlaylistContext(fresh.id, fresh.tracks || []);
      await ctx.refreshPlaylists();
    } catch (e) { setErr(String(e)); }
  }

  useEffect(() => {
    if (!selected) return;
    api.playlist(selected.id)
      .then(pl => {
        setSelected(pl);
        ctx.selectPlaylistContext(pl.id, pl.tracks || []);
      })
      .catch(() => {});
    // Solo interesa revalidar cuando cambia el listado de playlists.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ctx.playlists]);

  const playlistCtxId = selected ? `playlist:${selected.id}` : null;
  const lastId = playlistCtxId ? ctx.playbackContexts[playlistCtxId]?.lastId ?? null : null;
  const tracks = selected?.tracks || [];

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
              <p className="context-hint">Toca una pista para reproducir esta playlist desde ese punto.</p>
              <div className="track-list">
                {tracks.map((t: Track, i: number) => (
                  <div
                    key={`${t.video_id}-${i}`}
                    className={t.video_id === lastId ? 'track-row playable last-played' : 'track-row playable'}
                    role="button"
                    tabIndex={0}
                    title="Reproducir esta playlist desde aquí"
                    onClick={() => selected && void ctx.playFromContext(`playlist:${selected.id}`, tracks, i)}
                    onKeyDown={(e) => {
                      if ((e.key === 'Enter' || e.key === ' ') && selected) {
                        e.preventDefault();
                        void ctx.playFromContext(`playlist:${selected.id}`, tracks, i);
                      }
                    }}
                  >
                    {t.thumbnail && <img src={t.thumbnail} alt="" className="track-thumb" />}
                    <div className="track-meta">
                      <div className="track-title">{t.title}</div>
                      <div className="track-channel">{t.channel || ''}</div>
                    </div>
                    {t.video_id === lastId && <span className="last-played-badge">última</span>}
                    <div className="track-duration">{fmtTime(t.duration || 0)}</div>
                    <div className="track-actions">
                      <button
                        type="button"
                        title="Encolar sin reproducir"
                        onClick={(e) => {
                          e.stopPropagation();
                          void ctx.enqueue(t);
                        }}
                      >
                        Encolar
                      </button>
                      <button
                        type="button"
                        title="Quitar de la playlist"
                        onClick={(e) => {
                          e.stopPropagation();
                          void removeTrack(selected, t.video_id);
                        }}
                      >
                        ✕
                      </button>
                    </div>
                  </div>
                ))}
                {tracks.length === 0 && <div className="empty">Playlist vacía</div>}
              </div>
            </>
          ) : <div className="empty">Selecciona una playlist</div>}
        </div>
      </div>
    </section>
  );
}
