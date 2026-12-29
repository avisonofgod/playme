import { useState } from 'react';
import { api, type Playlist, type Track } from '../api/client';
import type { AppContext } from '../App';
import { fmtTime } from '../App';

function trackForPlaylist(t: Track): Track {
  return {
    video_id: t.video_id,
    title: t.title,
    channel: t.channel,
    duration: t.duration,
    thumbnail: t.thumbnail,
  };
}

export default function SearchScreen({ ctx }: { ctx: AppContext }) {
  const [q, setQ] = useState('');
  const [results, setResults] = useState<Track[]>([]);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const [pickerFor, setPickerFor] = useState<Track | null>(null);
  const [pickerErr, setPickerErr] = useState<string | null>(null);
  const [newPlaylistName, setNewPlaylistName] = useState('');
  const [savingPlaylist, setSavingPlaylist] = useState(false);

  async function doSearch(e: React.FormEvent) {
    e.preventDefault();
    if (!q.trim()) return;
    setLoading(true); setErr(null); setNotice(null);
    try {
      setResults(await api.search(q.trim()));
    } catch (e) { setErr(String(e)); }
    finally { setLoading(false); }
  }

  function openPlaylistPicker(t: Track) {
    setPickerFor(t);
    setPickerErr(null);
    setNewPlaylistName('');
    ctx.refreshPlaylists().catch(() => {});
  }

  async function addToPlaylist(playlist: Playlist) {
    if (!pickerFor || savingPlaylist) return;
    setSavingPlaylist(true);
    setPickerErr(null);
    try {
      await api.addTrackToPlaylist(playlist.id, trackForPlaylist(pickerFor));
      await ctx.refreshPlaylists();
      setNotice(`“${pickerFor.title}” añadida a “${playlist.name}”`);
      setPickerFor(null);
    } catch (e) {
      setPickerErr(String(e));
    } finally {
      setSavingPlaylist(false);
    }
  }

  async function createPlaylistAndAdd(e: React.FormEvent) {
    e.preventDefault();
    if (!pickerFor || !newPlaylistName.trim() || savingPlaylist) return;
    setSavingPlaylist(true);
    setPickerErr(null);
    try {
      const name = newPlaylistName.trim();
      const created = await api.createPlaylist(name);
      let id: string | undefined = created?.id;
      if (!id) {
        const all = await api.playlists();
        id = all.find(p => p.name === name)?.id;
      }
      if (!id) throw new Error('la playlist se creó pero no se pudo obtener su id');
      await api.addTrackToPlaylist(id, trackForPlaylist(pickerFor));
      await ctx.refreshPlaylists();
      setNotice(`“${pickerFor.title}” añadida a “${name}”`);
      setPickerFor(null);
    } catch (e) {
      setPickerErr(String(e));
    } finally {
      setSavingPlaylist(false);
    }
  }

  return (
    <section className="screen">
      <h1>Búsqueda</h1>
      <form className="search-form" onSubmit={doSearch}>
        <input
          value={q}
          onChange={e => setQ(e.target.value)}
          placeholder="Buscar en YouTube..."
          autoFocus
        />
        <button type="submit" disabled={loading}>{loading ? 'Buscando...' : 'Buscar'}</button>
      </form>
      {err && <div className="error-banner">{err}</div>}
      {notice && <div className="success-banner" onClick={() => setNotice(null)}>{notice}</div>}
      <div className="track-list">
        {results.map(t => (
          <div key={t.video_id} className="track-row">
            {t.thumbnail && <img src={t.thumbnail} alt="" className="track-thumb" />}
            <div className="track-meta">
              <div className="track-title">{t.title}</div>
              <div className="track-channel">{t.channel || ''}</div>
            </div>
            <div className="track-duration">{fmtTime(t.duration || 0)}</div>
            <div className="track-actions">
              <button title="Reproducir ahora" onClick={() => ctx.playNow(t)}>▶</button>
              <button onClick={() => ctx.enqueue(t)}>Encolar</button>
              <button title="Añadir a playlist" onClick={() => openPlaylistPicker(t)}>★</button>
              <button onClick={() => api.createDownload({ video_id: t.video_id, title: t.title }).then(() => ctx.refreshDownloads()).catch(() => {})}>⬇</button>
            </div>
          </div>
        ))}
        {!loading && results.length === 0 && <div className="empty">Sin resultados</div>}
      </div>

      {pickerFor && (
        <div className="modal-backdrop" onClick={() => setPickerFor(null)}>
          <div className="modal" onClick={e => e.stopPropagation()}>
            <div className="modal-header">
              <h2>Añadir a playlist</h2>
              <button className="modal-close" onClick={() => setPickerFor(null)}>✕</button>
            </div>
            <div className="modal-track">
              <strong>{pickerFor.title}</strong>
              <span>{pickerFor.channel || ''}</span>
            </div>
            {pickerErr && <div className="error-banner">{pickerErr}</div>}
            <div className="playlist-picker-list">
              {ctx.playlists.map(p => (
                <button key={p.id} className="playlist-picker-item" disabled={savingPlaylist} onClick={() => addToPlaylist(p)}>
                  <span>{p.name}</span>
                  <small>{p.track_count ?? p.tracks?.length ?? 0} pistas</small>
                </button>
              ))}
              {ctx.playlists.length === 0 && <div className="empty">No hay playlists todavía. Crea una para añadir esta pista.</div>}
            </div>
            <form className="inline-create" onSubmit={createPlaylistAndAdd}>
              <input
                value={newPlaylistName}
                onChange={e => setNewPlaylistName(e.target.value)}
                placeholder="Nueva playlist"
              />
              <button type="submit" disabled={!newPlaylistName.trim() || savingPlaylist}>
                {savingPlaylist ? 'Guardando…' : 'Crear y añadir'}
              </button>
            </form>
          </div>
        </div>
      )}
    </section>
  );
}
