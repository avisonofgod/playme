import type { AppContext } from '../App';
import { fmtTime } from '../App';

export default function QueueScreen({ ctx }: { ctx: AppContext }) {
  const queueCtx = ctx.playbackContexts.queue;
  const lastId = queueCtx?.lastId ?? null;

  return (
    <section className="screen">
      <div className="screen-header">
        <h1>Cola</h1>
        <button type="button" onClick={() => void ctx.clearQueue()} disabled={ctx.queue.length === 0}>
          Vaciar cola
        </button>
      </div>
      <p className="context-hint">Toca una pista para reproducir la cola desde ese punto.</p>
      <h2>Cola ({ctx.queue.length})</h2>
      <div className="track-list">
        {ctx.queue.map((t, i) => (
          <div
            key={`${t.video_id}-${i}`}
            className={t.video_id === lastId ? 'track-row playable last-played' : 'track-row playable'}
            role="button"
            tabIndex={0}
            title="Reproducir desde aquí"
            onClick={() => void ctx.playFromContext('queue', ctx.queue, i)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' || e.key === ' ') {
                e.preventDefault();
                void ctx.playFromContext('queue', ctx.queue, i);
              }
            }}
          >
            <div className="track-index">{i + 1}</div>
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
                title="Quitar de la cola"
                onClick={(e) => {
                  e.stopPropagation();
                  void ctx.removeQueueAt(i);
                }}
              >
                ✕
              </button>
            </div>
          </div>
        ))}
        {ctx.queue.length === 0 && <div className="empty">Cola vacía</div>}
      </div>
    </section>
  );
}
