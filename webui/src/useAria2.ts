import { useEffect, useRef, useState, useCallback } from 'react';
import { getTaskName } from './utils/taskUtils';
import { getApiUrl } from './hooks/useApiUrl';
import { apiFetch } from './utils/api';

export { getTaskName };

export interface Aria2File {
  path: string;
  length: string;
  completedLength: string;
  uris?: { uri: string; status: string }[];
}

export interface Aria2Task {
  gid: string;
  status: 'active' | 'waiting' | 'paused' | 'error' | 'complete' | 'removed';
  totalLength: string;
  completedLength: string;
  downloadSpeed: string;
  uploadSpeed: string;
  files: Aria2File[];
  bittorrent?: {
    info?: {
      name?: string;
    };
    infoHash?: string;
    mode?: string;
    announceList?: string[][];
  };
  followedBy?: string[];
  connections?: string;
  numSeeders?: string;
  errorCode?: string;
  errorMessage?: string;
  infoHash?: string;
  bitfield?: string;
  numPieces?: string;
}

export interface Aria2Peer {
  peerId?: string;
  ip?: string;
  port?: string;
  bitfield?: string;
  amChoking?: string;
  peerChoking?: string;
  downloadSpeed?: string;
  uploadSpeed?: string;
  seeding?: string;
}

export interface Aria2ServerInfo {
  uri?: string;
  currentUri?: string;
  currentConnections?: number | string;
  downloadSpeed?: string;
  index?: string;
  servers?: {
    uri?: string;
    currentUri?: string;
    downloadSpeed?: string;
  }[];
}

export interface Aria2GlobalStat {
  downloadSpeed: string;
  uploadSpeed: string;
  numActive: string;
  numWaiting: string;
  numStopped: string;
}

export type DisconnectReason = 'aria2_restarting' | 'network' | null;

export interface Aria2Event {
  id: string;
  type: 'complete' | 'error' | 'start' | 'pause' | 'stop';
  gid: string;
  timestamp: number;
}

interface RpcErrorPayload {
  code?: number;
  message?: string;
}

interface RpcResponse {
  id?: string;
  result?: unknown;
  error?: RpcErrorPayload;
  method?: string;
  params?: { gid?: string }[];
}

export function formatSpeed(bytesPerSec: number | string): string {
  const bytes = Number(bytesPerSec);
  if (isNaN(bytes) || bytes === 0) return '0 B/s';
  const k = 1024;
  const sizes = ['B/s', 'KB/s', 'MB/s', 'GB/s'];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

export function formatBytes(bytes: number | string): string {
  const b = Number(bytes);
  if (isNaN(b) || b === 0) return '0 B';
  const k = 1024;
  const sizes = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.floor(Math.log(b) / Math.log(k));
  return parseFloat((b / Math.pow(k, i)).toFixed(1)) + ' ' + sizes[i];
}

export function formatETA(completed: string, total: string, speed: string): string {
  const c = Number(completed);
  const t = Number(total);
  const s = Number(speed);
  if (isNaN(c) || isNaN(t) || isNaN(s) || s <= 0 || c >= t) return '--';
  const remainingBytes = t - c;
  const seconds = Math.ceil(remainingBytes / s);

  if (seconds >= 3600 * 24) {
    const days = Math.floor(seconds / (3600 * 24));
    return `${days}d`;
  }
  if (seconds >= 3600) {
    const hours = Math.floor(seconds / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    return `${hours}h ${minutes}m`;
  }
  if (seconds >= 60) {
    const minutes = Math.floor(seconds / 60);
    const remainingSeconds = seconds % 60;
    return `${minutes}m ${remainingSeconds}s`;
  }
  return `${seconds}s`;
}

export interface UseAria2Options {
  onUnauthorized?: () => void;
}

export function useAria2(options?: UseAria2Options) {
  const [status, setStatus] = useState<'connecting' | 'connected' | 'disconnected'>('connecting');
  const [disconnectReason, setDisconnectReason] = useState<DisconnectReason>(null);
  const [globalStat, setGlobalStat] = useState<Aria2GlobalStat>({
    downloadSpeed: '0',
    uploadSpeed: '0',
    numActive: '0',
    numWaiting: '0',
    numStopped: '0',
  });
  const [activeTasks, setActiveTasks] = useState<Aria2Task[]>([]);
  const [waitingTasks, setWaitingTasks] = useState<Aria2Task[]>([]);
  const [stoppedTasks, setStoppedTasks] = useState<Aria2Task[]>([]);
  const [globalOptions, setGlobalOptions] = useState<Record<string, string>>({});
  const [events, setEvents] = useState<Aria2Event[]>([]);

  const [selectedGid, setSelectedGid] = useState<string | null>(null);
  const [taskPeers, setTaskPeers] = useState<Aria2Peer[]>([]);
  const [taskServers, setTaskServers] = useState<Aria2ServerInfo[]>([]);
  const [speedHistory, setSpeedHistory] = useState<{ down: number[]; up: number[] }>({ down: [], up: [] });
  const [reconnectCountdown, setReconnectCountdown] = useState<number | null>(null);

  const onUnauthorizedRef = useRef<(() => void) | undefined>(options?.onUnauthorized);
  useEffect(() => {
    onUnauthorizedRef.current = options?.onUnauthorized;
  }, [options?.onUnauthorized]);

  const fetchHistory = useCallback(async () => {
    try {
      const res = await apiFetch(getApiUrl('history'));
      if (res.ok) {
        const data = (await res.json()) as Aria2Task[];
        setStoppedTasks(data || []);
        return data;
      }
      console.error('Failed to fetch history:', res.statusText);
    } catch (err) {
      console.error('Error fetching history:', err);
    }
    return undefined;
  }, []);

  const deleteHistoryTask = useCallback(
    async (gid: string) => {
      try {
        const res = await apiFetch(getApiUrl('history/delete'), {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ gid }),
        });
        if (res.ok) {
          await fetchHistory();
        } else {
          console.error('Failed to delete history task:', res.statusText);
        }
      } catch (err) {
        console.error('Error deleting history task:', err);
      }
    },
    [fetchHistory],
  );

  const clearHistoryTasks = useCallback(async () => {
    try {
      const res = await apiFetch(getApiUrl('history/clear'), {
        method: 'POST',
      });
      if (res.ok) {
        await fetchHistory();
      } else {
        console.error('Failed to clear history tasks:', res.statusText);
      }
    } catch (err) {
      console.error('Error clearing history tasks:', err);
    }
  }, [fetchHistory]);

  useEffect(() => {
    void (async () => {
      await fetchHistory();
    })();
    const timer = setInterval(() => {
      void fetchHistory();
    }, 4000);
    return () => clearInterval(timer);
  }, [fetchHistory]);

  const selectedGidRef = useRef<string | null>(null);
  useEffect(() => {
    selectedGidRef.current = selectedGid;
  }, [selectedGid]);

  const socketRef = useRef<WebSocket | null>(null);
  const unmountedRef = useRef(false);
  const reconnectTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const reconnectAttemptsRef = useRef(0);
  const countdownIntervalRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const pollTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pendingRequestsRef = useRef<Map<string, { resolve: (val: unknown) => void; reject: (err: unknown) => void }>>(
    new Map(),
  );

  const sendRpcRef = useRef<(method: string, params: unknown[], id: string) => void>(() => {});
  const sendBatchRpcRef = useRef<(requests: { method: string; params?: unknown[]; id: string }[]) => void>(() => {});
  const connectRef = useRef<() => void>(() => {});
  const scheduleNextRef = useRef<() => void>(() => {});

  const sendRpc = useCallback((method: string, params: unknown[] = [], id: string) => {
    if (socketRef.current && socketRef.current.readyState === WebSocket.OPEN) {
      const payload = {
        jsonrpc: '2.0',
        id,
        method,
        params,
      };
      socketRef.current.send(JSON.stringify(payload));
    }
  }, []);

  const sendBatchRpc = useCallback((requests: { method: string; params?: unknown[]; id: string }[]) => {
    if (socketRef.current && socketRef.current.readyState === WebSocket.OPEN) {
      const payload = requests.map((r) => ({
        jsonrpc: '2.0',
        id: r.id,
        method: r.method,
        params: r.params || [],
      }));
      socketRef.current.send(JSON.stringify(payload));
    }
  }, []);

  useEffect(() => {
    sendRpcRef.current = sendRpc;
    sendBatchRpcRef.current = sendBatchRpc;
  }, [sendRpc, sendBatchRpc]);

  const fetchGlobalOptions = useCallback(() => {
    sendRpcRef.current('aria2.getGlobalOption', [], 'getGlobalOption');
  }, []);

  const updateGlobalOptions = useCallback((opts: Record<string, string>) => {
    sendRpcRef.current('aria2.changeGlobalOption', [opts], 'changeGlobalOption');
    setTimeout(() => sendRpcRef.current('aria2.getGlobalOption', [], 'getGlobalOption'), 500);
  }, []);

  const handleSingleResponse = useCallback((res: RpcResponse) => {
    if (res.error) {
      console.error('RPC Error:', res.error);
      return;
    }
    const id = res.id;
    const result = res.result;

    if (id === 'globalStat') {
      const stat = result as Aria2GlobalStat;
      setGlobalStat(stat);
      const dl = Number(stat.downloadSpeed) || 0;
      const ul = Number(stat.uploadSpeed) || 0;
      setSpeedHistory((prev) => ({
        down: [...prev.down, dl].slice(-60),
        up: [...prev.up, ul].slice(-60),
      }));
    } else if (id === 'active') {
      setActiveTasks((result as Aria2Task[]) || []);
    } else if (id === 'waiting') {
      setWaitingTasks((result as Aria2Task[]) || []);
    } else if (id === 'stopped') {
      // Handled by persistent history API
    } else if (id === 'getGlobalOption') {
      setGlobalOptions((result as Record<string, string>) || {});
    } else if (id === 'getPeers') {
      setTaskPeers((result as Aria2Peer[]) || []);
    } else if (id === 'getServers') {
      setTaskServers((result as Aria2ServerInfo[]) || []);
    }
  }, []);

  const handleAria2Notification = useCallback(
    (msg: RpcResponse) => {
      const method = msg.method || '';
      const gid = msg.params?.[0]?.gid;
      if (!gid) return;

      const typeMap: Record<string, Aria2Event['type']> = {
        'aria2.onDownloadComplete': 'complete',
        'aria2.onDownloadError': 'error',
        'aria2.onDownloadStart': 'start',
        'aria2.onDownloadPause': 'pause',
        'aria2.onDownloadStop': 'stop',
        'aria2.onBtDownloadComplete': 'complete',
      };

      const eventType = typeMap[method];
      if (eventType) {
        const event: Aria2Event = {
          id: Date.now().toString(36) + Math.random().toString(36).slice(2),
          type: eventType,
          gid,
          timestamp: Date.now(),
        };
        setEvents((prev) => [...prev, event]);
        if (eventType === 'complete' || eventType === 'error' || eventType === 'stop') {
          void fetchHistory();
        }
      }
    },
    [fetchHistory],
  );

  const cleanup = useCallback(() => {
    if (socketRef.current) {
      socketRef.current.onclose = null;
      socketRef.current.onerror = null;
      socketRef.current.onmessage = null;
      socketRef.current.onopen = null;
      socketRef.current.close();
      socketRef.current = null;
    }
    if (pendingRequestsRef.current.size > 0) {
      pendingRequestsRef.current.forEach((entry) => {
        entry.reject(new Error('WebSocket disconnected'));
      });
      pendingRequestsRef.current.clear();
    }
    if (reconnectTimeoutRef.current) {
      clearTimeout(reconnectTimeoutRef.current);
      reconnectTimeoutRef.current = null;
    }
    if (pollTimeoutRef.current) {
      clearTimeout(pollTimeoutRef.current);
      pollTimeoutRef.current = null;
    }
    if (countdownIntervalRef.current) {
      clearInterval(countdownIntervalRef.current);
      countdownIntervalRef.current = null;
    }
    setReconnectCountdown(null);
  }, []);

  const scheduleReconnect = useCallback(() => {
    if (unmountedRef.current) return;
    reconnectAttemptsRef.current++;
    const delay = Math.min(1000 * Math.pow(2, reconnectAttemptsRef.current), 30000);
    let secondsLeft = Math.round(delay / 1000);
    setReconnectCountdown(secondsLeft);

    if (countdownIntervalRef.current) {
      clearInterval(countdownIntervalRef.current);
    }
    countdownIntervalRef.current = setInterval(() => {
      secondsLeft--;
      if (secondsLeft <= 0) {
        if (countdownIntervalRef.current) {
          clearInterval(countdownIntervalRef.current);
          countdownIntervalRef.current = null;
        }
        setReconnectCountdown(null);
      } else {
        setReconnectCountdown(secondsLeft);
      }
    }, 1000);

    reconnectTimeoutRef.current = setTimeout(() => {
      connectRef.current();
    }, delay);
  }, []);

  const connect = useCallback(() => {
    cleanup();
    setStatus('connecting');

    const protocol = location.protocol === 'https:' ? 'wss' : 'ws';
    const wsUrl = `${protocol}://${location.host}/jsonrpc`;

    try {
      const socket = new WebSocket(wsUrl);
      socketRef.current = socket;

      socket.onopen = () => {
        setStatus('connected');
        setDisconnectReason(null);
        reconnectAttemptsRef.current = 0;
        setReconnectCountdown(null);
        if (countdownIntervalRef.current) {
          clearInterval(countdownIntervalRef.current);
          countdownIntervalRef.current = null;
        }
        sendRpcRef.current('aria2.getGlobalOption', [], 'getGlobalOption');
      };

      socket.onmessage = (event: MessageEvent<string>) => {
        try {
          const parsed = JSON.parse(event.data) as RpcResponse | RpcResponse[];
          if (Array.isArray(parsed)) {
            parsed.forEach((r) => {
              if (r.id && pendingRequestsRef.current.has(r.id)) {
                const promiseCallbacks = pendingRequestsRef.current.get(r.id);
                if (promiseCallbacks) {
                  if (r.error) promiseCallbacks.reject(r.error);
                  else promiseCallbacks.resolve(r.result);
                  pendingRequestsRef.current.delete(r.id);
                }
              }
              handleSingleResponse(r);
            });
          } else {
            if (parsed.id && pendingRequestsRef.current.has(parsed.id)) {
              const promiseCallbacks = pendingRequestsRef.current.get(parsed.id);
              if (promiseCallbacks) {
                if (parsed.error) promiseCallbacks.reject(parsed.error);
                else promiseCallbacks.resolve(parsed.result);
                pendingRequestsRef.current.delete(parsed.id);
              }
            }
            if (parsed.method) {
              handleAria2Notification(parsed);
            } else if (parsed.id) {
              handleSingleResponse(parsed);
            }
          }
        } catch (e) {
          console.error('Failed to parse RPC response:', e);
        }
      };

      socket.onclose = (event: CloseEvent) => {
        setStatus('disconnected');
        if (pollTimeoutRef.current) {
          clearTimeout(pollTimeoutRef.current);
          pollTimeoutRef.current = null;
        }

        pendingRequestsRef.current.forEach(({ reject }) => {
          reject(new Error('WebSocket connection closed'));
        });
        pendingRequestsRef.current.clear();

        if (unmountedRef.current) return;

        if (event.code === 4401) {
          setDisconnectReason(null);
          setReconnectCountdown(null);
          onUnauthorizedRef.current?.();
          return;
        }

        if (event.code === 1011) {
          setDisconnectReason('aria2_restarting');
        } else {
          setDisconnectReason('network');
        }

        scheduleReconnect();
      };

      socket.onerror = (e) => {
        console.error('WebSocket error:', e);
        socket.close();
      };
    } catch (e) {
      console.error('Failed to initiate WebSocket:', e);
      setStatus('disconnected');
      setDisconnectReason('network');
      scheduleReconnect();
    }
  }, [cleanup, handleAria2Notification, handleSingleResponse, scheduleReconnect]);

  useEffect(() => {
    connectRef.current = connect;
  }, [connect]);

  useEffect(() => {
    unmountedRef.current = false;
    void Promise.resolve().then(() => {
      if (!unmountedRef.current) {
        connectRef.current();
      }
    });
    return () => {
      unmountedRef.current = true;
      cleanup();
    };
  }, [cleanup]);

  const poll = useCallback(() => {
    if (socketRef.current && socketRef.current.readyState === WebSocket.OPEN) {
      const reqs: { method: string; id: string; params?: unknown[] }[] = [
        { method: 'aria2.getGlobalStat', id: 'globalStat' },
        { method: 'aria2.tellActive', id: 'active' },
        { method: 'aria2.tellWaiting', params: [0, 1000], id: 'waiting' },
      ];
      if (selectedGidRef.current) {
        reqs.push({ method: 'aria2.getPeers', params: [selectedGidRef.current], id: 'getPeers' });
        reqs.push({ method: 'aria2.getServers', params: [selectedGidRef.current], id: 'getServers' });
      }
      sendBatchRpcRef.current(reqs);
    }
  }, []);

  const hasActiveTasks = activeTasks.length > 0 || Number(globalStat.numActive) > 0;
  const hasActiveTasksRef = useRef(hasActiveTasks);
  useEffect(() => {
    hasActiveTasksRef.current = hasActiveTasks;
  }, [hasActiveTasks]);

  const scheduleNext = useCallback(() => {
    if (pollTimeoutRef.current) {
      clearTimeout(pollTimeoutRef.current);
    }
    if (status !== 'connected') return;

    let delay = 3000;
    if (document.hidden) {
      delay = 10000;
    } else if (hasActiveTasksRef.current) {
      delay = 1000;
    }

    pollTimeoutRef.current = setTimeout(() => {
      poll();
      scheduleNextRef.current();
    }, delay);
  }, [status, poll]);

  useEffect(() => {
    scheduleNextRef.current = scheduleNext;
  }, [scheduleNext]);

  useEffect(() => {
    if (status === 'connected') {
      poll();
      scheduleNext();
    }
    return () => {
      if (pollTimeoutRef.current) {
        clearTimeout(pollTimeoutRef.current);
      }
    };
  }, [status, poll, scheduleNext]);

  useEffect(() => {
    const handleVisibilityChange = () => {
      if (status === 'connected') {
        scheduleNext();
      }
    };
    document.addEventListener('visibilitychange', handleVisibilityChange);
    return () => {
      document.removeEventListener('visibilitychange', handleVisibilityChange);
    };
  }, [status, scheduleNext]);

  useEffect(() => {
    if (status === 'connected') {
      scheduleNext();
    }
  }, [hasActiveTasks, status, scheduleNext]);

  useEffect(() => {
    if (status === 'connected' && selectedGid) {
      poll();
      scheduleNext();
    }
  }, [selectedGid, status, poll, scheduleNext]);

  const createRpcPromise = useCallback(<T = unknown>(id: string, sendFn: () => void) => {
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        if (pendingRequestsRef.current.has(id)) {
          pendingRequestsRef.current.delete(id);
          reject(new Error(`RPC request timed out (15s): ${id}`));
        }
      }, 15000);

      pendingRequestsRef.current.set(id, {
        resolve: (val) => {
          clearTimeout(timer);
          resolve(val as T);
        },
        reject: (err) => {
          clearTimeout(timer);
          reject(err);
        },
      });
      sendFn();
    });
  }, []);

  const addUri = useCallback(
    (uri: string, uriOptions?: Record<string, string>) => {
      const id = `action_addUri_${Date.now()}_${Math.random().toString(36).slice(2)}`;
      return createRpcPromise(id, () => {
        sendRpcRef.current('aria2.addUri', [[uri], uriOptions || {}], id);
      });
    },
    [createRpcPromise],
  );

  const changeTaskOption = useCallback(
    (gid: string, taskOptions: Record<string, string>) => {
      const id = `action_changeOption_${Date.now()}_${Math.random().toString(36).slice(2)}`;
      return createRpcPromise(id, () => {
        sendRpcRef.current('aria2.changeOption', [gid, taskOptions], id);
      });
    },
    [createRpcPromise],
  );

  const getTaskOptions = useCallback(
    (gid: string) => {
      const id = `action_getOption_${Date.now()}_${Math.random().toString(36).slice(2)}`;
      return createRpcPromise<Record<string, string>>(id, () => {
        sendRpcRef.current('aria2.getOption', [gid], id);
      });
    },
    [createRpcPromise],
  );

  const addTorrent = useCallback(
    (base64: string, torrentOptions?: Record<string, string>) => {
      const id = `action_addTorrent_${Date.now()}_${Math.random().toString(36).slice(2)}`;
      return createRpcPromise(id, () => {
        const params =
          torrentOptions && Object.keys(torrentOptions).length > 0 ? [base64, [], torrentOptions] : [base64];
        sendRpcRef.current('aria2.addTorrent', params, id);
      });
    },
    [createRpcPromise],
  );

  const pauseTask = useCallback(
    (gid: string) => {
      const id = `action_pause_${Date.now()}_${Math.random().toString(36).slice(2)}`;
      return createRpcPromise(id, () => {
        sendRpcRef.current('aria2.pause', [gid], id);
      });
    },
    [createRpcPromise],
  );

  const resumeTask = useCallback(
    (gid: string) => {
      const id = `action_unpause_${Date.now()}_${Math.random().toString(36).slice(2)}`;
      return createRpcPromise(id, () => {
        sendRpcRef.current('aria2.unpause', [gid], id);
      });
    },
    [createRpcPromise],
  );

  const removeTask = useCallback(
    (gid: string, taskStatus: string) => {
      const id = `action_remove_${Date.now()}_${Math.random().toString(36).slice(2)}`;
      return createRpcPromise(id, () => {
        if (taskStatus === 'active' || taskStatus === 'waiting' || taskStatus === 'paused') {
          sendRpcRef.current('aria2.forceRemove', [gid], id);
        } else {
          sendRpcRef.current('aria2.removeDownloadResult', [gid], id);
        }
      });
    },
    [createRpcPromise],
  );

  const clearStopped = useCallback(() => {
    const id = `action_purge_${Date.now()}_${Math.random().toString(36).slice(2)}`;
    void clearHistoryTasks();
    return createRpcPromise(id, () => {
      sendRpcRef.current('aria2.purgeDownloadResult', [], id);
    });
  }, [clearHistoryTasks, createRpcPromise]);

  const acknowledgeEvent = useCallback((eventId: string) => {
    setEvents((prev) => prev.filter((e) => e.id !== eventId));
  }, []);

  const clearEvents = useCallback(() => {
    setEvents([]);
  }, []);

  const visibleTaskPeers = selectedGid ? taskPeers : [];
  const visibleTaskServers = selectedGid ? taskServers : [];

  return {
    status,
    disconnectReason,
    globalStat,
    activeTasks,
    waitingTasks,
    stoppedTasks,
    globalOptions,
    events,
    selectedGid,
    taskPeers: visibleTaskPeers,
    taskServers: visibleTaskServers,
    speedHistory,
    reconnectCountdown,
    setSelectedGid,
    connect,
    addUri,
    addTorrent,
    pauseTask,
    resumeTask,
    removeTask,
    clearStopped,
    fetchGlobalOptions,
    updateGlobalOptions,
    changeTaskOption,
    getTaskOptions,
    acknowledgeEvent,
    clearEvents,
    fetchHistory,
    deleteHistoryTask,
    clearHistoryTasks,
  };
}
