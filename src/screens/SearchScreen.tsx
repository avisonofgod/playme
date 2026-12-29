import { useState } from 'react';
import { api, type Track } from '../api/client';
import type { AppContext } from '../App';
import { fmtTime } from '../App';

export default function SearchScreen({ ctx }: { ctx: AppContext }) {
  const [q, setQ] = useState('');
  const [results, setResults] = useState<Track[]>([]);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function doSearch(e: React.FormEvent) {
    e.preventDefault();
    if (!q.trim()) return;
    setLoading(true); setErr(null);
    try {
      setResults(await api.search(q.trim()));
    } catch (e) { setErr(String(e)); }
    finally { setLoading(false); }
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
              <button onClick={() => api.addFavorite(t).catch(() => {})}>★</button>
              <button onClick={() => api.createDownload({ video_id: t.video_id, title: t.title }).then(() => ctx.refreshDownloads()).catch(() => {})}>⬇</button>
            </div>
          </div>
        ))}
        {!loading && results.length === 0 && <div className="empty">Sin resultados</div>}
      </div>
    </section>
  );
}
