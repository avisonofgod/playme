import { useEffect, useState } from 'react';
import { api, type FavoriteEntry, type HistoryEntry, type Track } from '../api/client';
import type { AppContext } from '../App';
import { fmtTime } from '../App';

type LibTab = 'downloads' | 'favorites' | 'history';

export default function LibraryScreen({ ctx }: { ctx: AppContext }) {
  const [tab, setTab] = useState<LibTab>('downloads');
  const [items, setItems] = useState<Track[]>([]);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  async function load(t: LibTab) {
    setLoading(true); setErr(null);
    try {
      if (t === 'downloads') setItems(await api.library('downloads'));
      else if (t === 'favorites') setItems(await api.favorites() as FavoriteEntry[]);
      else setItems(await api.history() as HistoryEntry[]);
    } catch (e) { setErr(String(e)); setItems([]); }
    finally { setLoading(false); }
  }

  useEffect(() => { load(tab); }, [tab]);

  async function removeFav(videoId: string) {
    try { await api.removeFavorite(videoId); await load('favorites'); } catch { /* ignore */ }
  }

  return (
    <section className="screen">
      <h1>Biblioteca</h1>
      <div className="tabs">
        {(['downloads', 'favorites', 'history'] as LibTab[]).map(t => (
          <button key={t} className={tab === t ? 'tab active' : 'tab'} onClick={() => setTab(t)}>
            {t === 'downloads' ? 'Descargas' : t === 'favorites' ? 'Favoritos' : 'Historial'}
          </button>
        ))}
      </div>
      {err && <div className="error-banner">{err}</div>}
      <div className="track-list">
        {items.map((t, i) => (
          <div key={`${t.video_id}-${i}`} className="track-row">
            {t.thumbnail && <img src={t.thumbnail} alt="" className="track-thumb" />}
            <div className="track-meta">
              <div className="track-title">{t.title}</div>
              <div className="track-channel">{t.channel || ''}</div>
            </div>
            <div className="track-duration">{fmtTime(t.duration || 0)}</div>
            <div className="track-actions">
              <button onClick={() => ctx.enqueue(t)}>Encolar</button>
              {tab === 'favorites' && <button onClick={() => removeFav(t.video_id)}>✕</button>}
            </div>
          </div>
        ))}
        {!loading && items.length === 0 && <div className="empty">Sin elementos</div>}
      </div>
    </section>
  );
}
