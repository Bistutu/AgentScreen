export type FrameBusCallback = (seq: number) => void;

export interface FrameBus {
  emit(sessionId: string, seq: number): void;
  subscribe(sessionId: string, cb: FrameBusCallback): () => void;
  latest(sessionId: string): number;
  seed(seqs: Record<string, number> | undefined | null): void;
  clear(sessionId?: string): void;
  registerStageCanvas(sessionId: string, canvas: HTMLCanvasElement | null): void;
  getStageCanvas(sessionId: string): HTMLCanvasElement | null;
}

/**
 * Non-reactive per-session frame tick bus so live preview updates never
 * trigger Vue reactivity or VDOM re-renders.
 */
export function createFrameBus(): FrameBus {
  const latestSeqs = new Map<string, number>();
  const listeners = new Map<string, Set<FrameBusCallback>>();
  const stageCanvases = new Map<string, HTMLCanvasElement>();

  function emit(sessionId: string, seq: number): void {
    if (!sessionId || !Number.isFinite(seq)) return;
    latestSeqs.set(sessionId, seq);
    const set = listeners.get(sessionId);
    if (!set || set.size === 0) return;
    for (const cb of set) {
      cb(seq);
    }
  }

  function subscribe(sessionId: string, cb: FrameBusCallback): () => void {
    let set = listeners.get(sessionId);
    if (!set) {
      set = new Set<FrameBusCallback>();
      listeners.set(sessionId, set);
    }
    set.add(cb);
    let active = true;
    return () => {
      if (!active) return;
      active = false;
      const current = listeners.get(sessionId);
      if (!current) return;
      current.delete(cb);
      if (current.size === 0) {
        listeners.delete(sessionId);
      }
    };
  }

  function latest(sessionId: string): number {
    return latestSeqs.get(sessionId) ?? 0;
  }

  function seed(seqs: Record<string, number> | undefined | null): void {
    if (!seqs) return;
    for (const sessionId of Object.keys(seqs)) {
      const nextSeq = seqs[sessionId];
      if (!Number.isFinite(nextSeq)) continue;
      const prev = latestSeqs.get(sessionId) ?? 0;
      if (nextSeq > prev) {
        emit(sessionId, nextSeq);
      }
    }
  }

  function clear(sessionId?: string): void {
    if (sessionId === undefined) {
      latestSeqs.clear();
      listeners.clear();
      stageCanvases.clear();
      return;
    }
    latestSeqs.delete(sessionId);
    listeners.delete(sessionId);
    stageCanvases.delete(sessionId);
  }

  function registerStageCanvas(sessionId: string, canvas: HTMLCanvasElement | null): void {
    if (!sessionId) return;
    if (canvas) {
      stageCanvases.set(sessionId, canvas);
    } else {
      stageCanvases.delete(sessionId);
    }
  }

  function getStageCanvas(sessionId: string): HTMLCanvasElement | null {
    return stageCanvases.get(sessionId) ?? null;
  }

  return {
    emit,
    subscribe,
    latest,
    seed,
    clear,
    registerStageCanvas,
    getStageCanvas,
  };
}

export const frameBus = createFrameBus();
