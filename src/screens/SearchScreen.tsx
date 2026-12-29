import { useRef, useState } from 'react';
import { api, type Playlist, type Track } from '../api/client';
import type { AppContext } from '../App';
import { fmtTime, SEARCH_PAGE_SIZE } from '../App';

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
  const [notice, setNotice] = useState<string | null>(null);
  const [pickerFor, setPickerFor] = useState<Track | null>(null);
  const [pickerErr, setPickerErr] = useState<string | null>(null);
  const [newPlaylistName, setNewPlaylistName] = useState('');
  const [savingPlaylist, setSavingPlaylist] = useState(false);
  const touchStartX = useRef<number | null>(null);

  const page = ctx.search.page;
  const pageStart = page * SEARCH_PAGE_SIZE;
  const visibleResults = ctx.search.results.slice(pageStart, pageStart + SEARCH_PAGE_SIZE);
  const hasLoadedNext = ctx.search.results.length > (page + 1) * SEARCH_PAGE_SIZE;
  const canNext = !ctx.search.loading && ctx.search.results.length > 0 && (hasLoadedNext || !ctx.search.exhausted);
  const lastId = ctx.playbackContexts.search?.lastId ?? null;

  async function doSearch(e: React.FormEvent) {
    e.preventDefault();
    setNotice(null);
    await ctx.performSearch();
  }

  function handleTouchStart(e: React.TouchEvent<HTMLDivElement>) {
    touchStartX.current = e.touches[0]?.clientX ?? null;
  }

  function handleTouchEnd(e: React.TouchEvent<HTMLDivElement>) {
    if (touchStartX.current === null) return;
    const endX = e.changedTouches[0]?.clientX ?? touchStartX.current;
    const dx = endX - touchStartX.current;
    touchStartX.current = null;
    if (Math.abs(dx) < 45) return;
    if (dx < 0 && canNext) void ctx.goToSearchPage(page + 1);
    if (dx > 0 && page > 0) void ctx.goToSearchPage(page - 1);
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
          value={ctx.search.query}
          onChange={e => ctx.setSearchQuery(e.target.value)}
          placeholder="Buscar en YouTube..."
          autoFocus
        />
        <button type="submit" disabled={ctx.search.loading}>{ctx.search.loading ? 'Buscando...' : 'Buscar'}</button>
      </form>
      {ctx.search.error && <div className="error-banner">{ctx.search.error}</div>}
      {notice && <div className="success-banner" onClick={() => setNotice(null)}>{notice}</div>}
      <p className="context-hint">Toca un resultado para reproducir la página visible desde ese punto.</p>
      <div className="search-results" onTouchStart={handleTouchStart} onTouchEnd={handleTouchEnd}>
        <div className="track-list">
          {visibleResults.map((t, i) => (
            <div
              key={`${t.video_id}-${pageStart + i}`}
              className={t.video_id === lastId ? 'track-row playable last-played' : 'track-row playable'}
              role="button"
              tabIndex={0}
              title="Reproducir resultados desde aquí"
              onClick={() => void ctx.playFromContext('search', visibleResults, i)}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ' ') {
                  e.preventDefault();
                  void ctx.playFromContext('search', visibleResults, i);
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
                  onClick={(e) => {
                    e.stopPropagation();
                    void ctx.enqueue(t);
                  }}
                >
                  Encolar
                </button>
                <button
                  type="button"
                  title="Añadir a playlist"
                  onClick={(e) => {
                    e.stopPropagation();
                    openPlaylistPicker(t);
                  }}
                >
                  ★
                </button>
                <button
                  type="button"
                  title="Descargar"
                  onClick={(e) => {
                    e.stopPropagation();
                    api.createDownload({ video_id: t.video_id, title: t.title })
                      .then(() => ctx.refreshDownloads())
                      .catch(() => {});
                  }}
                >
                  ⬇
                </button>
              </div>
            </div>
          ))}
          {!ctx.search.loading && ctx.search.results.length === 0 && <div className="empty">Sin resultados</div>}
        </div>
        {ctx.search.results.length > 0 && (
          <div className="pagination-controls">
            <button type="button" aria-label="Página anterior" disabled={page === 0 || ctx.search.loading} onClick={() => void ctx.goToSearchPage(page - 1)}>{'<'}</button>
            <span>Página {page + 1} · {ctx.search.results.length} resultados cargados</span>
            <button type="button" aria-label="Página siguiente" disabled={!canNext} onClick={() => void ctx.goToSearchPage(page + 1)}>{'>'}</button>
          </div>
        )}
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
