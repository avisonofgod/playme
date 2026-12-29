import { api } from '../api/client';
import type { AppContext } from '../App';
import { fmtTime } from '../App';

export default function QueueScreen({ ctx }: { ctx: AppContext }) {
  async function remove(index: number) {
    try { await api.removeFromQueue(index); await ctx.refreshQueue(); } catch { /* ignore */ }
  }
  async function clear() {
    try { await api.setQueue([], 0); await ctx.refreshQueue(); } catch { /* ignore */ }
  }
  return (
    <section className="screen">
      <div className="screen-header">
        <h1>Cola / Now Playing</h1>
        <button onClick={clear} disabled={ctx.queue.length === 0}>Vaciar cola</button>
      </div>
      <div className="now-playing">
        {ctx.player.current ? (
          <>
            {ctx.player.current.thumbnail && <img src={ctx.player.current.thumbnail} alt="" className="np-thumb" />}
            <div>
              <div className="np-title">{ctx.player.current.title}</div>
              <div className="np-channel">{ctx.player.current.channel}</div>
              <div className="np-controls">
                <button title="Barajar cola" onClick={ctx.shuffleQueue} disabled={ctx.queue.length < 2}>🔀</button>
                <button onClick={() => ctx.control('prev')}>⏮</button>
                <button onClick={() => ctx.control(ctx.player.playing ? 'pause' : 'play')}>{ctx.player.playing ? '⏸' : '▶'}</button>
                <button onClick={() => ctx.control('next')}>⏭</button>
                <button onClick={() => ctx.control('stop')}>⏹</button>
              </div>
            </div>
          </>
        ) : <div className="empty">Nada en reproducción</div>}
      </div>
      <h2>Cola ({ctx.queue.length})</h2>
      <div className="track-list">
        {ctx.queue.map((t, i) => (
          <div key={`${t.video_id}-${i}`} className={i === ctx.player.queue_index ? 'track-row current-queue-row' : 'track-row'}>
            <div className="track-index">{i + 1}</div>
            {t.thumbnail && <img src={t.thumbnail} alt="" className="track-thumb" />}
            <div className="track-meta">
              <div className="track-title">{t.title}</div>
              <div className="track-channel">{t.channel || ''}</div>
            </div>
            <div className="track-duration">{fmtTime(t.duration || 0)}</div>
            <div className="track-actions">
              <button title="Reproducir desde aquí" onClick={() => ctx.control('play', { value: i })}>▶</button>
              <button onClick={() => remove(i)}>✕</button>
            </div>
          </div>
        ))}
        {ctx.queue.length === 0 && <div className="empty">Cola vacía</div>}
      </div>
    </section>
  );
}
