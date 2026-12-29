import { useState } from 'react';
import { api } from '../api/client';
import type { AppContext } from '../App';

function isFinishedOrFailed(status?: string): boolean {
  const s = (status || '').toLowerCase();
  return s === 'completed' || s === 'complete' || s === 'done' || s === 'error' || s === 'failed';
}

export default function DownloadsScreen({ ctx }: { ctx: AppContext }) {
  const [url, setUrl] = useState('');
  const [err, setErr] = useState<string | null>(null);
  const [cleaning, setCleaning] = useState(false);

  const cleanable = ctx.downloads.filter(d => isFinishedOrFailed(d.status));

  async function start(e: React.FormEvent) {
    e.preventDefault();
    if (!url.trim()) return;
    try {
      await api.createDownload({ url: url.trim() });
      setUrl('');
      await ctx.refreshDownloads();
    } catch (e) { setErr(String(e)); }
  }

  async function remove(id: string) {
    try { await api.deleteDownload(id); await ctx.refreshDownloads(); } catch (e) { setErr(String(e)); }
  }

  async function clearFinished() {
    if (cleanable.length === 0 || cleaning) return;
    if (!window.confirm(`¿Eliminar ${cleanable.length} descargas completadas o con error?`)) return;
    setCleaning(true);
    setErr(null);
    try {
      const results = await Promise.allSettled(cleanable.map(d => api.deleteDownload(d.id)));
      await ctx.refreshDownloads();
      const failed = results.filter(r => r.status === 'rejected').length;
      if (failed > 0) setErr(`No se pudieron eliminar ${failed} descargas`);
    } catch (e) {
      setErr(String(e));
    } finally {
      setCleaning(false);
    }
  }

  return (
    <section className="screen">
      <div className="screen-header">
        <h1>Descargas en curso</h1>
        <button onClick={clearFinished} disabled={cleanable.length === 0 || cleaning}>
          {cleaning ? 'Limpiando…' : `Limpiar (${cleanable.length})`}
        </button>
      </div>
      <form className="search-form" onSubmit={start}>
        <input value={url} onChange={e => setUrl(e.target.value)} placeholder="URL del video" />
        <button type="submit">Descargar</button>
      </form>
      {err && <div className="error-banner">{err}</div>}
      <div className="download-list">
        {ctx.downloads.map(d => {
          const pct = d.total && d.total > 0 ? Math.min(100, ((d.progress || 0) / d.total) * 100) : (d.progress || 0);
          return (
            <div key={d.id} className="download-row">
              {d.thumbnail && <img src={d.thumbnail} alt="" className="track-thumb" />}
              <div className="track-meta">
                <div className="track-title">{d.title || d.video_id || d.id}</div>
                <div className="track-channel">{d.channel || ''} · {d.status || 'pendiente'}</div>
                <div className="progress"><div className="progress-fill" style={{ width: `${pct}%` }} /></div>
                {d.error && <div className="error-text">{d.error}</div>}
              </div>
              <div className="track-actions">
                <button onClick={() => remove(d.id)}>✕</button>
              </div>
            </div>
          );
        })}
        {ctx.downloads.length === 0 && <div className="empty">Sin descargas</div>}
      </div>
    </section>
  );
}
