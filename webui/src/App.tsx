import { useState, useEffect, useCallback, useRef, useMemo } from 'react';
import { 
  ArrowDown, 
  ArrowUp, 
  Plus, 
  Search, 
  Sun, 
  Moon, 
  Folder, 
  Activity, 
  Menu,
  Link,
  X,
  CheckCircle,
  Share2,
  Film,
  Music,
  FileText,
  Box,
  AlertCircle,
  Settings,
  LogOut,
  RefreshCw,
} from 'lucide-react';
import { useAria2, formatBytes, formatSpeed } from './useAria2';
import type {
  Aria2Task,
  Aria2GlobalStat,
  Aria2Peer,
  Aria2ServerInfo,
  Aria2Event,
  DisconnectReason,
} from './useAria2';
import SettingsPanel from './SettingsPanel';
import { SmartDownloadProvider } from './SmartDownload';
import { useSmartDownload } from './smartDownloadContext';
import { useToast } from './toastContext';
import { useApiUrl } from './hooks/useApiUrl';
import {
  apiFetch,
  setUnauthorizedHandler,
  type AppConfigResponse,
  type AuthMeResponse,
} from './utils/api';
import { 
  getTaskName, 
  getFileExtension,
  isTorrentCompleted, 
  isTorrent, 
  isAudio, 
  isVideo, 
  isVideoName,
  isDoc, 
  isSoftware, 
  isMetadataTask,
  getFileCategory,
  isTvShowName,
  resolveMediaDownloadDir,
  sanitizeMagnetLink,
  isGoogleDriveUrl,
  extractGdriveId,
  parseDownloadUrls
} from './utils/taskUtils';

import ConfirmModal from './components/ConfirmModal';
import AddDownloadModal from './components/AddDownloadModal';
import TaskDetailsDrawer from './components/TaskDetailsDrawer';
import DashboardPage from './components/DashboardPage';
import DownloadsPage from './components/DownloadsPage';
import Sparkline from './components/Sparkline';
import SearchTorrentsPage from './components/SearchTorrentsPage';
import LoginPage from './components/LoginPage';

const DEFAULT_APP_CONFIG: AppConfigResponse = {
  version: 'v1.0.0',
  features: { search: false },
  jackettPublicUrl: '',
};

function App() {
  const [theme, setTheme] = useState<'dark' | 'light'>(() => {
    return (localStorage.getItem('ariazero_theme') as 'dark' | 'light') || 'dark';
  });
  const [authStatus, setAuthStatus] = useState<'loading' | 'unauthenticated' | 'authenticated'>('loading');
  const [authEnabled, setAuthEnabled] = useState(true);
  const [username, setUsername] = useState('');
  const [appConfig, setAppConfig] = useState<AppConfigResponse>(DEFAULT_APP_CONFIG);

  const toggleTheme = useCallback(() => {
    setTheme((prev) => {
      const next = prev === 'dark' ? 'light' : 'dark';
      localStorage.setItem('ariazero_theme', next);
      return next;
    });
  }, []);

  const handleUnauthorized = useCallback(() => {
    setAuthStatus((prev) => (prev === 'unauthenticated' ? prev : 'unauthenticated'));
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(handleUnauthorized);
    return () => setUnauthorizedHandler(null);
  }, [handleUnauthorized]);

  const loadConfig = useCallback(async () => {
    try {
      const cfgRes = await apiFetch('/api/config', { skipAuthRedirect: true });
      if (cfgRes.ok) {
        const cfgData = (await cfgRes.json()) as Partial<AppConfigResponse>;
        setAppConfig({
          version: cfgData.version || 'v1.0.0',
          features: {
            search: Boolean(cfgData.features?.search),
          },
          jackettPublicUrl: cfgData.jackettPublicUrl || '',
        });
      }
    } catch {
      // Keep safe defaults
    }
  }, []);

  const checkSessionAndConfig = useCallback(async () => {
    try {
      const res = await apiFetch('/api/auth/me', { skipAuthRedirect: true });
      if (!res.ok) {
        setAuthStatus('unauthenticated');
        return;
      }
      const me = (await res.json()) as AuthMeResponse;
      setAuthEnabled(me.authEnabled);
      if (!me.authenticated) {
        setUsername('');
        setAuthStatus('unauthenticated');
        return;
      }
      setUsername(me.username || 'admin');
      await loadConfig();
      setAuthStatus('authenticated');
    } catch {
      setAuthStatus('unauthenticated');
    }
  }, [loadConfig]);

  useEffect(() => {
    void (async () => {
      await checkSessionAndConfig();
    })();
  }, [checkSessionAndConfig]);

  const handleLoginSuccess = useCallback(
    async (loggedUser: string) => {
      setUsername(loggedUser);
      await checkSessionAndConfig();
    },
    [checkSessionAndConfig],
  );

  const handleLogout = useCallback(async () => {
    try {
      await apiFetch('/api/auth/logout', { method: 'POST', skipAuthRedirect: true });
    } catch {
      // Ignore network error during logout
    } finally {
      setUsername('');
      setAuthStatus('unauthenticated');
    }
  }, []);

  if (authStatus === 'loading') {
    return (
      <div
        className={`min-h-screen flex items-center justify-center font-sans ${
          theme === 'light' ? 'theme-light bg-page-bg text-text-main' : 'bg-page-bg text-text-main'
        }`}
      >
        <div className="flex flex-col items-center gap-3">
          <div className="w-8 h-8 border-2 border-cyan-400 border-t-transparent rounded-full animate-spin" />
          <p className="text-xs text-text-dim font-medium">Đang kiểm tra phiên đăng nhập...</p>
        </div>
      </div>
    );
  }

  if (authStatus === 'unauthenticated') {
    return (
      <LoginPage
        theme={theme}
        toggleTheme={toggleTheme}
        onLoginSuccess={(u) => {
          void handleLoginSuccess(u);
        }}
      />
    );
  }

  return (
    <AuthenticatedApp
      theme={theme}
      toggleTheme={toggleTheme}
      authEnabled={authEnabled}
      username={username}
      appConfig={appConfig}
      onLogout={() => {
        void handleLogout();
      }}
      onUnauthorized={handleUnauthorized}
    />
  );
}

interface AuthenticatedAppProps {
  theme: 'dark' | 'light';
  toggleTheme: () => void;
  authEnabled: boolean;
  username: string;
  appConfig: AppConfigResponse;
  onLogout: () => void;
  onUnauthorized: () => void;
}

function AuthenticatedApp({
  theme,
  toggleTheme,
  authEnabled,
  username,
  appConfig,
  onLogout,
  onUnauthorized,
}: AuthenticatedAppProps) {
  const {
    status,
    disconnectReason,
    globalStat,
    activeTasks,
    waitingTasks,
    stoppedTasks,
    globalOptions,
    events,
    selectedGid,
    taskPeers,
    taskServers,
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
    deleteHistoryTask,
    clearHistoryTasks
  } = useAria2({ onUnauthorized });

  const { showToast } = useToast();
  const { getApiUrl } = useApiUrl();

  const [activeTab, setActiveTab] = useState<'dashboard' | 'downloads' | 'search' | 'settings'>('dashboard');
  const [showAddModal, setShowAddModal] = useState(false);
  const [searchQuery, setSearchQuery] = useState('');
  const [selectedCategory, setSelectedCategory] = useState<string>('all');

  const [modalInitialUris, setModalInitialUris] = useState('');
  const [modalInitialMode, setModalInitialMode] = useState<'link' | 'torrent'>('link');

  const effectiveTab = !appConfig.features.search && activeTab === 'search' ? 'dashboard' : activeTab;

  // Refs to avoid stale closures in addUriWithCategory callback
  const activeTasksRef = useRef<Aria2Task[]>([]);
  const stoppedTasksRef = useRef<Aria2Task[]>([]);
  const globalOptionsRef = useRef<Record<string, string>>({});
  useEffect(() => { activeTasksRef.current = [...activeTasks, ...waitingTasks]; }, [activeTasks, waitingTasks]);
  useEffect(() => { stoppedTasksRef.current = stoppedTasks; }, [stoppedTasks]);
  useEffect(() => { globalOptionsRef.current = globalOptions; }, [globalOptions]);

  // Shared helper to resolve destination directory from filename (routes TV Series to TV Shows/<Show>/Season XX)
  const resolveCategoryDir = useCallback(async (filename: string, baseDir: string): Promise<string | undefined> => {
    if (!filename || !baseDir) return undefined;
    const cleanBaseDir = baseDir.replace(/[/\\]+$/, '') || '/downloads';
    const category = getFileCategory(filename);

    if (category === 'video' || isVideoName(filename)) {
      return resolveMediaDownloadDir({
        title: filename,
        category: isTvShowName(filename) ? 'tv' : 'movies',
        baseDir: cleanBaseDir,
        apiUrl: getApiUrl('resolve-media-dir'),
      });
    }

    let subfolder = '';
    if (category === 'audio') subfolder = localStorage.getItem('ariazero_audio_folder') || 'Audio';
    else if (category === 'documents') subfolder = localStorage.getItem('ariazero_doc_folder') || 'Documents';
    else if (category === 'software') subfolder = localStorage.getItem('ariazero_software_folder') || 'Software';

    return subfolder ? `${cleanBaseDir}/${subfolder}` : undefined;
  }, [getApiUrl]);

  // Wrap addUri with auto-categorization and Google Drive resolution
  const addUriWithCategory = useCallback(async (uri: string, options?: Record<string, string>) => {
    const sanitizedUri = sanitizeMagnetLink(uri);

    // 1. Check if link is already active or waiting in Aria2
    const gdriveId = isGoogleDriveUrl(sanitizedUri) ? extractGdriveId(sanitizedUri) : null;
    const isAlreadyActive = activeTasksRef.current.some(t => {
      return t.files?.some(f => f.uris?.some(u => {
        const cleanU = u.uri.replace(/[,\s;]+$/, '').trim();
        if (cleanU === sanitizedUri) return true;
        if (gdriveId && isGoogleDriveUrl(cleanU) && extractGdriveId(cleanU) === gdriveId) return true;
        return false;
      }));
    });
    if (isAlreadyActive) {
      showToast({
        type: 'warning',
        title: 'Tệp đang được tải',
        message: 'Liên kết này đã có trong danh sách Active Downloads đang tải về!'
      });
      return;
    }

    // 2. Check if already completed in stoppedTasks
    const isAlreadyCompleted = stoppedTasksRef.current.some(t => {
      if (t.status !== 'complete') return false;
      return t.files?.some(f => f.uris?.some(u => {
        const cleanU = u.uri.replace(/[,\s;]+$/, '').trim();
        if (cleanU === sanitizedUri) return true;
        if (gdriveId && isGoogleDriveUrl(cleanU) && extractGdriveId(cleanU) === gdriveId) return true;
        return false;
      }));
    });
    if (isAlreadyCompleted) {
      showToast({
        type: 'warning',
        title: 'Tệp đã tải hoàn tất',
        message: 'Liên kết này đã được tải về thành công trước đó (nằm trong mục Completed)!'
      });
      return;
    }

    // Handle Google Drive links
    if (isGoogleDriveUrl(sanitizedUri)) {
      showToast({
        type: 'info',
        title: 'Google Drive Link Detected',
        message: 'Resolving direct download URL from Google Drive...'
      });
      try {
        const resolveUrl = `${getApiUrl('resolve-gdrive')}?url=${encodeURIComponent(sanitizedUri)}`;
        const res = await apiFetch(resolveUrl);
        if (res.ok) {
          const data = await res.json();
          if (data.alreadyCompleted) {
            showToast({
              type: 'warning',
              title: 'Tệp đã tải xong trước đó',
              message: `Tệp "${data.filename}" đã có sẵn trong thư mục máy chủ (không tải trùng lặp).`
            });
            return;
          }
          if (data.alreadyQueued) {
            showToast({
              type: 'info',
              title: 'Đã có trong hàng chờ',
              message: data.queueMessage || `Tệp "${data.filename || 'Google Drive'}" đã có sẵn trong Hàng chờ Google Drive (đang đợi mở Quota)!`
            });
            return;
          }
          if (data.directUrl) {
            const mergedOptions: Record<string, string> = { ...options };
            if (data.filename) {
              mergedOptions.out = data.filename;
            }
            if (data.authHeader) {
              mergedOptions.header = `User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36\r\n${data.authHeader}`;
            } else {
              mergedOptions.header = 'User-Agent: Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/122.0.0.0 Safari/537.36';
            }

            // Auto-categorize if filename is known
            if (data.filename && !mergedOptions.dir) {
              const baseDir = globalOptionsRef.current.dir || '/downloads';
              const resolvedDir = await resolveCategoryDir(data.filename, baseDir);
              if (resolvedDir) {
                mergedOptions.dir = resolvedDir;
              }
            }

            showToast({
              type: 'success',
              title: 'Google Drive Resolved',
              message: `Starting download: ${data.filename || 'Google Drive File'}`
            });
            return addUri(data.directUrl, Object.keys(mergedOptions).length > 0 ? mergedOptions : undefined);
          } else if (data.error) {
            showToast({
              type: 'info',
              title: 'Google Drive Auto-Queued (24h Retry)',
              message: data.queueMessage || 'Link Google Drive bị dính 24h Quota. AriaZero đã TỰ ĐỘNG THÊM VÀO HÀNG CHỜ và sẽ tự động kiểm tra mỗi 30 phút để tải về ngay khi Google mở lại Quota!'
            });
            return;
          }
        }
      } catch (err) {
        console.error('Failed to resolve Google Drive link:', err);
      }
    }

    const autoCategorizeEnabled = localStorage.getItem('ariazero_auto_categorize_enabled') !== 'false';
    const baseDir = globalOptionsRef.current.dir || '/downloads';

    const mergedOptions: Record<string, string> = { ...options };
    if (!mergedOptions.dir && autoCategorizeEnabled && baseDir) {
      let filename = '';
      if (sanitizedUri.startsWith('magnet:')) {
        const match = sanitizedUri.match(/[?&]dn=([^&]+)/);
        if (match) {
          filename = decodeURIComponent(match[1]).replace(/\+/g, ' ');
        }
      } else {
        try {
          const cleanUri = sanitizedUri.split('?')[0].split('#')[0];
          const parts = cleanUri.split('/');
          filename = decodeURIComponent(parts[parts.length - 1] || '');
        } catch {
          const parts = sanitizedUri.split('/');
          filename = decodeURIComponent(parts[parts.length - 1] || '');
        }
      }

      if (filename) {
        const resolvedDir = await resolveCategoryDir(filename, baseDir);
        if (resolvedDir) {
          mergedOptions.dir = resolvedDir;
        }
      }
    }
    return addUri(sanitizedUri, Object.keys(mergedOptions).length > 0 ? mergedOptions : undefined);
  }, [addUri, showToast, getApiUrl, resolveCategoryDir]);

  // Smart download handler: when a link is detected from clipboard/magnet/drag
  const handleLinkDetected = useCallback((url: string, source?: 'url_param' | 'clipboard' | 'drag') => {
    const isGDrive = isGoogleDriveUrl(url);
    if (source === 'url_param') {
      setModalInitialUris(url);
      setModalInitialMode('link');
      setShowAddModal(true);
      showToast({
        type: 'info',
        title: isGDrive ? 'Google Drive Link Detected' : 'Magnet Link Detected',
        message: 'Opened download popup',
        duration: 3000,
      });
    } else {
      showToast({
        type: 'info',
        title: isGDrive ? 'Google Drive Link Detected' : 'Link Detected',
        message: url.length > 60 ? url.slice(0, 60) + '…' : url,
        action: {
          label: isGDrive ? 'Tải ngay (Download)' : 'Download Now',
          onClick: () => {
            addUriWithCategory(url);
          },
        },
        duration: 8000,
      });
    }
  }, [addUriWithCategory, showToast]);

  const addTorrentWithCategory = useCallback(async (base64: string, options?: Record<string, string>, filename?: string) => {
    const autoCategorizeEnabled = localStorage.getItem('ariazero_auto_categorize_enabled') !== 'false';
    const baseDir = globalOptionsRef.current.dir || '/downloads';
    const mergedOptions: Record<string, string> = { ...options };
    if (!mergedOptions.dir && autoCategorizeEnabled && filename) {
      const resolvedDir = await resolveCategoryDir(filename, baseDir);
      if (resolvedDir) {
        mergedOptions.dir = resolvedDir;
      }
    }
    return addTorrent(base64, Object.keys(mergedOptions).length > 0 ? mergedOptions : undefined);
  }, [addTorrent, resolveCategoryDir]);

  const handleTorrentDetected = useCallback((base64: string, filename: string) => {
    showToast({
      type: 'info',
      title: 'Torrent File Detected',
      message: filename,
      action: {
        label: 'Download Now',
        onClick: async () => {
          await addTorrentWithCategory(base64, undefined, filename);
          showToast({
            type: 'success',
            title: 'Torrent Download Started',
            message: `Adding ${filename} to queue`,
          });
        },
      },
      duration: 8000,
    });
  }, [addTorrentWithCategory, showToast]);

  // Bandwidth Scheduler execution
  useEffect(() => {
    let config = {
      enabled: false,
      start: '08:00',
      end: '18:00',
      dlLimit: '500K',
      ulLimit: '50K',
      dlNormal: '0',
      ulNormal: '0'
    };

    const loadConfig = () => {
      config = {
        enabled: localStorage.getItem('ariazero_scheduler_enabled') === 'true',
        start: localStorage.getItem('ariazero_scheduler_start') || '08:00',
        end: localStorage.getItem('ariazero_scheduler_end') || '18:00',
        dlLimit: localStorage.getItem('ariazero_scheduler_dl_limit') || '500K',
        ulLimit: localStorage.getItem('ariazero_scheduler_ul_limit') || '50K',
        dlNormal: localStorage.getItem('ariazero_scheduler_dl_normal') || '0',
        ulNormal: localStorage.getItem('ariazero_scheduler_ul_normal') || '0'
      };
    };

    const checkScheduler = () => {
      if (!config.enabled) return;

      const now = new Date();
      const current = `${String(now.getHours()).padStart(2, '0')}:${String(now.getMinutes()).padStart(2, '0')}`;
      
      const isInside =
        config.start <= config.end
          ? current >= config.start && current < config.end
          : current >= config.start || current < config.end;

      const targetDl = isInside ? config.dlLimit : config.dlNormal;
      const targetUl = isInside ? config.ulLimit : config.ulNormal;

      const currentOptions = globalOptionsRef.current;
      const currentDl = currentOptions['max-overall-download-limit'];
      const currentUl = currentOptions['max-overall-upload-limit'];

      // Only update if there's a difference and options are loaded
      if (Object.keys(currentOptions).length > 0 && (currentDl !== targetDl || currentUl !== targetUl)) {
        updateGlobalOptions({
          'max-overall-download-limit': targetDl,
          'max-overall-upload-limit': targetUl
        });
        showToast({
          type: 'info',
          title: 'Scheduler Limit Applied',
          message: `DL: ${targetDl === '0' ? 'Unlimited' : targetDl} | UL: ${targetUl === '0' ? 'Unlimited' : targetUl}`,
        });
      }
    };

    const handleConfigChange = () => {
      loadConfig();
      checkScheduler();
    };

    // Load initially and check
    loadConfig();
    checkScheduler();
    
    // Check every 10s (only time comparison, no localStorage reads!)
    const timer = setInterval(checkScheduler, 10000);

    // Listen for scheduler change events from the SettingsPanel
    window.addEventListener('ariazero_scheduler_changed', handleConfigChange);

    // Force check when tab wakes up from sleep/background
    const handleVisibility = () => {
      if (document.visibilityState === 'visible') {
        loadConfig();
        checkScheduler();
      }
    };
    document.addEventListener('visibilitychange', handleVisibility);

    return () => {
      clearInterval(timer);
      window.removeEventListener('ariazero_scheduler_changed', handleConfigChange);
      document.removeEventListener('visibilitychange', handleVisibility);
    };
  }, [updateGlobalOptions, showToast]);

  // Events effect has been moved to AppContent to access retryTask and sound alerts easily.

  // Request browser notification permission once
  useEffect(() => {
    if ('Notification' in window && Notification.permission === 'default') {
      Notification.requestPermission();
    }
  }, []);

  const getStatusBadge = () => {
    switch (status) {
      case 'connected':
        return (
          <span className="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium bg-emerald-500/10 text-emerald-400 border border-emerald-500/20">
            <span className="w-1.5 h-1.5 mr-1.5 bg-emerald-400 rounded-full animate-pulse"></span>
            Connected
          </span>
        );
      case 'connecting':
        return (
          <span className="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium bg-cyan-500/10 text-cyan-400 border border-cyan-500/20 animate-pulse">
            Connecting...
          </span>
        );
      case 'disconnected':
        return (
          <span className="inline-flex items-center px-2.5 py-0.5 rounded-full text-xs font-medium bg-rose-500/10 text-rose-400 border border-rose-500/20">
            <AlertCircle className="w-3.5 h-3.5 mr-1" />
            Disconnected
          </span>
        );
    }
  };

  const allActiveAndWaiting = useMemo(() => [...activeTasks, ...waitingTasks], [activeTasks, waitingTasks]);

  return (
    <SmartDownloadProvider onLinkDetected={handleLinkDetected} onTorrentDetected={handleTorrentDetected}>
      <AppContent
        activeTab={effectiveTab}
        setActiveTab={setActiveTab}
        showAddModal={showAddModal}
        setShowAddModal={setShowAddModal}
        searchQuery={searchQuery}
        setSearchQuery={setSearchQuery}
        getStatusBadge={getStatusBadge}
        globalStat={globalStat}
        activeTasks={activeTasks}
        waitingTasks={waitingTasks}
        stoppedTasks={stoppedTasks}
        allActiveAndWaiting={allActiveAndWaiting}
        status={status}
        disconnectReason={disconnectReason}
        globalOptions={globalOptions}
        pauseTask={pauseTask}
        resumeTask={resumeTask}
        removeTask={removeTask}
        clearStopped={clearStopped}
        fetchGlobalOptions={fetchGlobalOptions}
        updateGlobalOptions={updateGlobalOptions}
        addUri={addUriWithCategory}
        addTorrent={addTorrentWithCategory}
        selectedGid={selectedGid}
        taskPeers={taskPeers}
        taskServers={taskServers}
        speedHistory={speedHistory}
        setSelectedGid={setSelectedGid}
        theme={theme}
        toggleTheme={toggleTheme}
        selectedCategory={selectedCategory}
        setSelectedCategory={setSelectedCategory}
        modalInitialUris={modalInitialUris}
        modalInitialMode={modalInitialMode}
        setModalInitialUris={setModalInitialUris}
        setModalInitialMode={setModalInitialMode}
        connect={connect}
        reconnectCountdown={reconnectCountdown}
        changeTaskOption={changeTaskOption}
        getTaskOptions={getTaskOptions}
        events={events}
        acknowledgeEvent={acknowledgeEvent}
        deleteHistoryTask={deleteHistoryTask}
        clearHistoryTasks={clearHistoryTasks}
        authEnabled={authEnabled}
        username={username}
        appConfig={appConfig}
        onLogout={onLogout}
      />
    </SmartDownloadProvider>
  );
}

interface AppContentProps {
  activeTab: 'dashboard' | 'downloads' | 'search' | 'settings';
  setActiveTab: React.Dispatch<React.SetStateAction<'dashboard' | 'downloads' | 'search' | 'settings'>>;
  showAddModal: boolean;
  setShowAddModal: React.Dispatch<React.SetStateAction<boolean>>;
  searchQuery: string;
  setSearchQuery: React.Dispatch<React.SetStateAction<string>>;
  getStatusBadge: () => React.ReactNode;
  globalStat: Aria2GlobalStat;
  activeTasks: Aria2Task[];
  waitingTasks: Aria2Task[];
  stoppedTasks: Aria2Task[];
  allActiveAndWaiting: Aria2Task[];
  status: 'connecting' | 'connected' | 'disconnected';
  disconnectReason: DisconnectReason;
  globalOptions: Record<string, string>;
  pauseTask: (gid: string) => void;
  resumeTask: (gid: string) => void;
  removeTask: (gid: string, status: string) => void;
  clearStopped: () => void;
  fetchGlobalOptions: () => void;
  updateGlobalOptions: (options: Record<string, string>) => void;
  addUri: (uri: string, options?: Record<string, string>) => Promise<unknown>;
  addTorrent: (base64: string, options?: Record<string, string>, filename?: string) => Promise<unknown>;
  selectedGid: string | null;
  taskPeers: Aria2Peer[];
  taskServers: Aria2ServerInfo[];
  speedHistory: { down: number[]; up: number[] };
  setSelectedGid: React.Dispatch<React.SetStateAction<string | null>>;
  theme: 'dark' | 'light';
  toggleTheme: () => void;
  selectedCategory: string;
  setSelectedCategory: React.Dispatch<React.SetStateAction<string>>;
  modalInitialUris: string;
  modalInitialMode: 'link' | 'torrent';
  setModalInitialUris: React.Dispatch<React.SetStateAction<string>>;
  setModalInitialMode: React.Dispatch<React.SetStateAction<'link' | 'torrent'>>;

  connect: () => void;
  reconnectCountdown: number | null;
  changeTaskOption: (gid: string, options: Record<string, string>) => Promise<unknown>;
  getTaskOptions: (gid: string) => Promise<Record<string, string>>;
  events: Aria2Event[];
  acknowledgeEvent: (id: string) => void;
  deleteHistoryTask: (gid: string) => Promise<void>;
  clearHistoryTasks: () => Promise<void>;
  authEnabled: boolean;
  username: string;
  appConfig: AppConfigResponse;
  onLogout: () => void;
}

type WindowWithWebkitAudio = Window & { webkitAudioContext?: typeof AudioContext };

function playNotificationBeep() {
  try {
    const AudioContextClass = window.AudioContext || (window as WindowWithWebkitAudio).webkitAudioContext;
    if (!AudioContextClass) return;
    const ctx = new AudioContextClass();
    const osc = ctx.createOscillator();
    const gain = ctx.createGain();

    osc.type = 'sine';
    osc.frequency.setValueAtTime(600, ctx.currentTime);
    
    // Clean fade out to avoid clicks
    gain.gain.setValueAtTime(0.2, ctx.currentTime);
    gain.gain.exponentialRampToValueAtTime(0.001, ctx.currentTime + 0.15);

    osc.connect(gain);
    gain.connect(ctx.destination);

    osc.start();
    osc.stop(ctx.currentTime + 0.15);
  } catch (e) {
    console.error('Failed to play notification beep:', e);
  }
}


function AppContent({
  activeTab, setActiveTab, showAddModal, setShowAddModal,
  searchQuery, setSearchQuery,
  getStatusBadge, globalStat,
  activeTasks, waitingTasks, stoppedTasks, allActiveAndWaiting,
  status, disconnectReason, globalOptions, pauseTask, resumeTask, removeTask, clearStopped,
  fetchGlobalOptions, updateGlobalOptions, addUri, addTorrent,
  selectedGid, taskPeers, taskServers, speedHistory, setSelectedGid,
  theme, toggleTheme, selectedCategory, setSelectedCategory,
  modalInitialUris, modalInitialMode, setModalInitialUris, setModalInitialMode,
  connect, reconnectCountdown, changeTaskOption, getTaskOptions,
  events, acknowledgeEvent,
  deleteHistoryTask, clearHistoryTasks,
  authEnabled, username, appConfig, onLogout,
}: AppContentProps) {
  const { isDragging } = useSmartDownload();
  const [showMobileSidebar, setShowMobileSidebar] = useState(false);

  const activeCount = useMemo(() => {
    return allActiveAndWaiting.filter((t: Aria2Task) => t.status === 'active' && !isTorrentCompleted(t) && !isMetadataTask(t)).length;
  }, [allActiveAndWaiting]);

  const { showToast } = useToast();
  const { getApiUrl } = useApiUrl();

  const retryCountsRef = useRef<Map<string, number>>(new Map());
  const retryTimeoutsRef = useRef<Map<string, ReturnType<typeof setTimeout>>>(new Map());

  useEffect(() => {
    const timeouts = retryTimeoutsRef.current;
    return () => {
      timeouts.forEach(clearTimeout);
      timeouts.clear();
    };
  }, []);

  // Ref to hold the latest tasks to check for existence during scheduled retries
  const allTasksRef = useRef<Aria2Task[]>([]);
  useEffect(() => {
    allTasksRef.current = [...activeTasks, ...waitingTasks, ...stoppedTasks];
  }, [activeTasks, waitingTasks, stoppedTasks]);

  // Disk Space State
  interface DiskSpaceInfo {
    total: number;
    used: number;
    free: number;
  }
  const [diskSpace, setDiskSpace] = useState<DiskSpaceInfo | null>(null);

  // Fetch disk space from `/api/disk`
  const fetchDiskSpace = useCallback(async () => {
    try {
      const url = getApiUrl('disk');
      const res = await apiFetch(url);
      if (res.ok) {
        const data = await res.json();
        setDiskSpace(data);
      }
    } catch (e) {
      console.error('Failed to fetch disk space:', e);
    }
  }, [getApiUrl]);

  useEffect(() => {
    void (async () => {
      await fetchDiskSpace();
    })();
    const interval = setInterval(() => {
      void fetchDiskSpace();
    }, 15000);
    return () => clearInterval(interval);
  }, [fetchDiskSpace]);

  // Task Removal States
  const [taskToRemove, setTaskToRemove] = useState<Aria2Task | null>(null);
  const [deleteFilesOnDisk, setDeleteFilesOnDisk] = useState(false);
  const [isDeletingFiles, setIsDeletingFiles] = useState(false);

  // Bulk Clear States
  const [showClearAllConfirm, setShowClearAllConfirm] = useState(false);
  const [deleteClearAllFiles, setDeleteClearAllFiles] = useState(false);
  const [isClearingAll, setIsClearingAll] = useState(false);

  // Helper to resolve paths to delete for a task
  const getPathsToDelete = useCallback((task: Aria2Task): string[] => {
    if (!task.files || task.files.length === 0) return [];
    
    const itemsToDelete = new Set<string>();
    for (const f of task.files) {
      let p = f.path;
      if (!p) continue;
      if (!p.startsWith('/downloads/') && !p.startsWith('/')) {
        p = `/downloads/${p}`;
      }
      if (p.startsWith('/downloads/')) {
        itemsToDelete.add(p);
        itemsToDelete.add(`${p}.aria2`);
      }
    }
    
    return Array.from(itemsToDelete);
  }, []);

  const handleInitiateRemove = (task: Aria2Task) => {
    setTaskToRemove(task);
    setDeleteFilesOnDisk(false);
  };

  const handleConfirmRemove = async () => {
    if (!taskToRemove) return;
    const tid = retryTimeoutsRef.current.get(taskToRemove.gid);
    if (tid) {
      clearTimeout(tid);
      retryTimeoutsRef.current.delete(taskToRemove.gid);
    }
    
    setIsDeletingFiles(true);
    try {
      const paths = deleteFilesOnDisk
        ? getPathsToDelete(taskToRemove)
        : getPathsToDelete(taskToRemove).filter(p => p.endsWith('.aria2'));
        
      if (paths.length > 0) {
        const url = getApiUrl('delete-files');
        const res = await apiFetch(url, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ files: paths })
        });
        
        if (!res.ok) {
          console.error('Failed to delete files on disk');
        } else {
          const data = await res.json();
          if (data.errors && data.errors.length > 0) {
            showToast({
              type: 'warning',
              title: 'Partial file deletion',
              message: data.errors.join(', ')
            });
          } else if (deleteFilesOnDisk) {
            showToast({
              type: 'success',
              title: 'Files deleted',
              message: 'Successfully deleted downloaded files from disk.'
            });
          }
        }
      }
    } catch (e) {
      console.error('Error during file deletion:', e);
      showToast({
        type: 'error',
        title: 'Error deleting files',
        message: 'An error occurred while trying to delete files from disk.'
      });
    } finally {
      // Await removeTask so aria2 fully processes forceRemove/removeDownloadResult
      // before the backend API tries to clean up the same task
      try {
        await removeTask(taskToRemove.gid, taskToRemove.status);
      } catch {
        // Ignore errors - task may already be removed
      }
      // Always delete from history regardless of status to prevent
      // background poller from re-inserting the task into SQLite
      await deleteHistoryTask(taskToRemove.gid);
      setTaskToRemove(null);
      setIsDeletingFiles(false);
      setTimeout(fetchDiskSpace, 1000);
    }
  };

  const handleConfirmClearAll = async () => {
    setIsClearingAll(true);
    try {
      const completedSeedingTasks = [...activeTasks, ...waitingTasks].filter(t => isTorrentCompleted(t) && !isMetadataTask(t));
      const seedingGids = new Set(completedSeedingTasks.map(t => t.gid));
      const allCompletedTasks = [...completedSeedingTasks, ...stoppedTasks.filter(t => !seedingGids.has(t.gid))];

      const allPaths: string[] = [];
      for (const task of allCompletedTasks) {
        const paths = getPathsToDelete(task);
        if (deleteClearAllFiles) {
          allPaths.push(...paths);
        } else {
          allPaths.push(...paths.filter(p => p.endsWith('.aria2')));
        }
      }
      
      if (allPaths.length > 0) {
        const url = getApiUrl('delete-files');
        const res = await apiFetch(url, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ files: allPaths })
        });
        
        if (res.ok) {
          const data = await res.json();
          if (data.errors && data.errors.length > 0) {
            showToast({
              type: 'warning',
              title: 'Partial file deletion',
              message: 'Some files could not be deleted.'
            });
          } else if (deleteClearAllFiles) {
            showToast({
              type: 'success',
              title: 'Files deleted',
              message: 'Successfully deleted files for all stopped tasks.'
            });
          }
        }
      }

      // Stop and remove completed seeding tasks from aria2
      for (const task of completedSeedingTasks) {
        try {
          await removeTask(task.gid, task.status);
        } catch (e) {
          console.error(`Failed to remove seeding task ${task.gid}:`, e);
        }
      }
    } catch (e) {
      console.error('Error clearing all files:', e);
    } finally {
      clearStopped();
      await clearHistoryTasks();
      setShowClearAllConfirm(false);
      setIsClearingAll(false);
      setTimeout(fetchDiskSpace, 1000);
    }
  };

  // Retry logic
  const retryTask = useCallback(async (task: Aria2Task) => {
    const rawUrl = task.infoHash 
      ? `magnet:?xt=urn:btih:${task.infoHash}` 
      : (task.files?.[0]?.uris?.[0]?.uri || null);
      
    if (rawUrl) {
      const gdriveId = extractGdriveId(rawUrl);
      const isGDrive = isGoogleDriveUrl(rawUrl) || Boolean(gdriveId);

      // For Google Drive tasks, reconstruct canonical URL and re-resolve to get fresh direct download link
      if (isGDrive && gdriveId) {
        const canonicalUrl = `https://drive.google.com/file/d/${gdriveId}/view`;
        try {
          await removeTask(task.gid, task.status);
        } catch {
          // Ignore errors - task may already be removed
        }
        await deleteHistoryTask(task.gid);
        void addUri(canonicalUrl);
        return;
      }

      // Preserve .aria2 control files so Aria2 can resume downloading instead of starting from scratch
      void addUri(rawUrl);
      try {
        await removeTask(task.gid, task.status);
      } catch {
        // Ignore errors - task may already be removed
      }
      await deleteHistoryTask(task.gid);
      showToast({
        type: 'success',
        title: 'Retrying Download',
        message: `Started retrying task: ${getTaskName(task)}`
      });
      setTimeout(fetchDiskSpace, 1000);
    } else {
      showToast({
        type: 'error',
        title: 'Retry Failed',
        message: 'Could not retrieve original download link for this task.'
      });
    }
  }, [addUri, removeTask, deleteHistoryTask, showToast, fetchDiskSpace]);

  // Process aria2 events inside AppContent to access retryTask and play notification sound
  useEffect(() => {
    if (events.length === 0) return;

    const getTaskRetryKey = (t: Aria2Task): string => {
      if (t.infoHash) return `bt:${t.infoHash.toLowerCase()}`;
      const uri = t.files?.[0]?.uris?.[0]?.uri;
      if (uri) return `url:${uri.split('?')[0]}`;
      const btName = t.bittorrent?.info?.name;
      if (btName) return `btname:${btName.toLowerCase()}`;
      return `name:${getTaskName(t).toLowerCase()}`;
    };

    for (const event of events) {
      if (event.type === 'complete') {
        const completedTask = [...activeTasks, ...waitingTasks, ...stoppedTasks].find(t => t.gid === event.gid);
        const taskName = completedTask ? getTaskName(completedTask) : '';

        if (completedTask) {
          retryCountsRef.current.delete(getTaskRetryKey(completedTask));
        }
        const existingTid = retryTimeoutsRef.current.get(event.gid);
        if (existingTid) {
          clearTimeout(existingTid);
          retryTimeoutsRef.current.delete(event.gid);
        }

        // Only show notifications for genuine completed downloads:
        // Ignore if task is not found, or is a metadata download, or is an empty/bogus small task (<5MB for video)
        const isBogusOrMetadata = !completedTask || 
          isMetadataTask(completedTask) || 
          !taskName ||
          taskName === event.gid ||
          (Number(completedTask.totalLength) < 5 * 1024 * 1024 && isVideo(getFileExtension(taskName)));

        if (!isBogusOrMetadata) {
          showToast({
            type: 'success',
            title: 'Download Complete',
            message: `Task "${taskName}" finished successfully`,
          });

          const soundEnabled = localStorage.getItem('ariazero_sound_enabled') !== 'false';
          if (soundEnabled) {
            playNotificationBeep();
          }

          if (Notification.permission === 'granted') {
            new Notification('AriaZero — Download Complete', {
              body: `Task "${taskName}" finished`,
              icon: '/favicon.ico',
            });
          }
        }
      } else if (event.type === 'error') {
        const autoRetryEnabled = localStorage.getItem('ariazero_auto_retry_enabled') !== 'false';
        const maxRetryCount = Number(localStorage.getItem('ariazero_auto_retry_count') || '3');
        const retryDelaySec = Number(localStorage.getItem('ariazero_auto_retry_delay') || '5');

        const failedTask = [...activeTasks, ...waitingTasks, ...stoppedTasks].find(t => t.gid === event.gid);
        const retryKey = failedTask ? getTaskRetryKey(failedTask) : `gid:${event.gid}`;

        const currentRetryCount = retryCountsRef.current.get(retryKey) || 0;

        if (autoRetryEnabled && currentRetryCount < maxRetryCount) {
          if (failedTask) {
            const nextRetry = currentRetryCount + 1;
            retryCountsRef.current.set(retryKey, nextRetry);
            
            showToast({
              type: 'info',
              title: `Auto-Retrying Download`,
              message: `Task "${getTaskName(failedTask)}" failed. Retrying ${nextRetry}/${maxRetryCount} in ${retryDelaySec}s...`,
              duration: retryDelaySec * 1000
            });

            const tid = setTimeout(() => {
              retryTimeoutsRef.current.delete(event.gid);
              const taskStillExists = allTasksRef.current.some(t => t.gid === event.gid);
              if (taskStillExists) {
                retryTask(failedTask);
              } else {
                console.log(`Task ${event.gid} was deleted by user during retry delay. Skipping retry.`);
              }
            }, retryDelaySec * 1000);
            retryTimeoutsRef.current.set(event.gid, tid);
          } else {
            showToast({
              type: 'error',
              title: 'Download Error',
              message: `Task ${event.gid} encountered an error`,
            });
          }
        } else {
          const taskName = failedTask ? getTaskName(failedTask) : event.gid;
          showToast({
            type: 'error',
            title: 'Download Error',
            message: `Task "${taskName}" encountered an error`,
          });
        }
      }
      acknowledgeEvent(event.id);
    }
  }, [events, acknowledgeEvent, showToast, activeTasks, waitingTasks, stoppedTasks, retryTask]);

  // Derived state stats calculations memoized
  const allTasks = useMemo(() => {
    const activeGids = new Set(allActiveAndWaiting.map(t => t.gid));
    const cleanStopped = stoppedTasks.filter(t => !activeGids.has(t.gid));
    return [...allActiveAndWaiting, ...cleanStopped].filter((t: Aria2Task) => !isMetadataTask(t));
  }, [allActiveAndWaiting, stoppedTasks]);

  const categoryCounts = useMemo(() => {
    let active = 0;
    let completed = 0;
    let error = 0;
    let torrent = 0;
    let video = 0;
    let audio = 0;
    let doc = 0;
    let software = 0;

    const activeGids = new Set<string>();

    allActiveAndWaiting.forEach((t: Aria2Task) => {
      if (isMetadataTask(t)) return;
      activeGids.add(t.gid);
      if (t.status === 'active' && !isTorrentCompleted(t)) {
        active++;
      }
      if (isTorrentCompleted(t)) {
        completed++;
      }
    });

    stoppedTasks.forEach((t: Aria2Task) => {
      if (isMetadataTask(t)) return;
      if (activeGids.has(t.gid)) return; // Avoid counting active seeding torrents twice
      if (t.status === 'complete') {
        completed++;
      } else if (t.status === 'error') {
        error++;
      }
    });

    allTasks.forEach((t: Aria2Task) => {
      if (isTorrent(t)) torrent++;
      const ext = getFileExtension(getTaskName(t));
      if (isVideo(ext)) video++;
      else if (isAudio(ext)) audio++;
      else if (isDoc(ext)) doc++;
      else if (isSoftware(ext)) software++;
    });

    return { active, completed, error, torrent, video, audio, doc, software };
  }, [allActiveAndWaiting, stoppedTasks, allTasks]);

  const categories = useMemo(() => [
    { id: 'all', label: 'All Tasks', icon: Folder, count: allTasks.length },
    { id: 'active', label: 'Active', icon: Activity, count: categoryCounts.active },
    { id: 'completed', label: 'Completed', icon: CheckCircle, count: categoryCounts.completed },
    { id: 'error', label: 'Error', icon: AlertCircle, count: categoryCounts.error },
    { id: 'torrents', label: 'Torrents', icon: Share2, count: categoryCounts.torrent },
    { id: 'video', label: 'Video', icon: Film, count: categoryCounts.video },
    { id: 'audio', label: 'Audio', icon: Music, count: categoryCounts.audio },
    { id: 'documents', label: 'Documents', icon: FileText, count: categoryCounts.doc },
    { id: 'software', label: 'Software / Zip', icon: Box, count: categoryCounts.software },
  ], [allTasks.length, categoryCounts]);


  const selectedTask = useMemo(() => {
    return [...allActiveAndWaiting, ...stoppedTasks].find(t => t.gid === selectedGid);
  }, [allActiveAndWaiting, stoppedTasks, selectedGid]);

  const handleAddSubmit = async (mode: 'link' | 'torrent', uris: string, torrentFile: { name: string; base64: string } | null) => {
    if (mode === 'link') {
      const parsedUris = parseDownloadUrls(uris);
      for (const uri of parsedUris) {
        try {
          await addUri(uri);
          if (!isGoogleDriveUrl(uri)) {
            showToast({
              type: 'success',
              title: 'Download Started',
              message: 'Task added to queue successfully.'
            });
          }
        } catch (err: unknown) {
          console.error('Failed to add URI:', err);
          const errMsg = err instanceof Error ? err.message : String(err || 'Failed to add task to Aria2.');
          showToast({
            type: 'error',
            title: 'Failed to Add Task',
            message: `Error: ${errMsg}`
          });
        }
      }
    } else {
      if (!torrentFile) return;
      try {
        await addTorrent(torrentFile.base64, undefined, torrentFile.name);
        showToast({
          type: 'success',
          title: 'Torrent Started',
          message: 'Torrent task added to queue successfully.'
        });
      } catch (err: unknown) {
        console.error('Failed to add torrent:', err);
        const errMsg = err instanceof Error ? err.message : String(err || 'Failed to add torrent to Aria2.');
        showToast({
          type: 'error',
          title: 'Failed to Add Torrent',
          message: `Error: ${errMsg}`
        });
      }
    }
  };

  const renderSidebarContent = (isMobile = false) => {
    return (
      <>
        <div className="p-5 border-b border-border-main flex items-center justify-between flex-shrink-0">
          <div className="flex items-center gap-2.5">
            <div className="bg-cyan-500/15 p-1.5 rounded-lg border border-cyan-500/30">
              <Activity className="w-5 h-5 text-cyan-400" />
            </div>
            <span className="text-xl font-bold tracking-tight bg-gradient-to-r from-cyan-400 to-blue-400 bg-clip-text text-transparent">
              AriaZero
            </span>
          </div>
          {isMobile && (
            <button 
              onClick={() => setShowMobileSidebar(false)}
              className="text-text-dim hover:text-text-main p-1 rounded-lg transition-colors md:hidden cursor-pointer"
            >
              <X className="w-5 h-5" />
            </button>
          )}
        </div>
        
        {/* Navigation Tabs */}
        <nav className="px-4 py-4 space-y-1 flex-1 overflow-y-auto">
          <button 
            onClick={() => {
              setActiveTab('dashboard');
              if (isMobile) setShowMobileSidebar(false);
            }}
            className={`w-full flex items-center gap-3 px-4 py-2.5 rounded-lg text-sm font-medium transition-all cursor-pointer ${
              activeTab === 'dashboard' 
                ? 'bg-cyan-500/8 text-cyan-400 border-l-2 border-cyan-400' 
                : 'text-text-dim hover:bg-page-bg/40 hover:text-text-main border-l-2 border-transparent'
            }`}
          >
            <Activity className="w-4 h-4" />
            Dashboard
          </button>
          
          <button 
            onClick={() => {
              setActiveTab('downloads');
              if (isMobile) setShowMobileSidebar(false);
            }}
            className={`w-full flex items-center gap-3 px-4 py-2.5 rounded-lg text-sm font-medium transition-all cursor-pointer ${
              activeTab === 'downloads' 
                ? 'bg-cyan-500/8 text-cyan-400 border-l-2 border-cyan-400' 
                : 'text-text-dim hover:bg-page-bg/40 hover:text-text-main border-l-2 border-transparent'
            }`}
          >
            <ArrowDown className="w-4 h-4" />
            Downloads
            {activeCount > 0 && (
              <span className="ml-auto bg-cyan-500/15 text-cyan-400 border border-cyan-500/20 text-xs px-2 py-0.5 rounded-full">
                {activeCount}
              </span>
            )}
          </button>
          
          {appConfig.features.search && (
            <button
              onClick={() => {
                setActiveTab('search');
                if (isMobile) setShowMobileSidebar(false);
              }}
              className={`w-full flex items-center gap-3 px-4 py-2.5 rounded-lg text-sm font-medium transition-all cursor-pointer ${
                activeTab === 'search'
                  ? 'bg-cyan-500/8 text-cyan-400 border-l-2 border-cyan-400'
                  : 'text-text-dim hover:bg-page-bg/40 hover:text-text-main border-l-2 border-transparent'
              }`}
            >
              <Search className="w-4 h-4" />
              Search Torrents
            </button>
          )}
          
          <button 
            onClick={() => {
              setActiveTab('settings');
              if (isMobile) setShowMobileSidebar(false);
            }}
            className={`w-full flex items-center gap-3 px-4 py-2.5 rounded-lg text-sm font-medium transition-all cursor-pointer ${
              activeTab === 'settings' 
                ? 'bg-cyan-500/8 text-cyan-400 border-l-2 border-cyan-400' 
                : 'text-text-dim hover:bg-page-bg/40 hover:text-text-main border-l-2 border-transparent'
            }`}
          >
            <Settings className="w-4 h-4" />
            Settings
          </button>
        </nav>

        {/* Sidebar Footer */}
        {diskSpace && (
          <div className="p-4 border-t border-border-main bg-page-bg/30 shrink-0">
            <div>
              <div className="flex items-center justify-between text-xs text-text-dim mb-1.5">
                <span className="flex items-center gap-1.5">
                  <Folder className="w-3.5 h-3.5 text-cyan-400" />
                  Disk Storage
                </span>
                <span className="font-mono text-[10px] text-text-main font-semibold">
                  {formatBytes(diskSpace.free)} free
                </span>
              </div>
              <div className="bg-page-bg/40 border border-border-main/20 rounded-full h-1.5 overflow-hidden mb-1">
                <div 
                  style={{ width: `${Math.round((diskSpace.used / diskSpace.total) * 100)}%` }} 
                  className="h-full rounded-full bg-gradient-to-r from-cyan-500 to-blue-500"
                ></div>
              </div>
              <div className="flex justify-between text-[9px] text-text-dim/80 font-mono">
                <span>Used: {formatBytes(diskSpace.used)}</span>
                <span>Total: {formatBytes(diskSpace.total)}</span>
              </div>
            </div>
          </div>
        )}
      </>
    );
  };

  return (
    <div className={`flex h-screen overflow-hidden font-sans relative ${theme === 'light' ? 'theme-light bg-page-bg text-text-main' : 'bg-page-bg text-text-main'}`}>

      {/* Drag & Drop Overlay */}
      {isDragging && (
        <div className="absolute inset-0 z-[100] bg-page-bg/85 backdrop-blur-md flex items-center justify-center">
          <div className="border-2 border-dashed border-cyan-500/50 rounded-2xl p-16 flex flex-col items-center gap-4 animate-pulse">
            <Link className="w-12 h-12 text-cyan-400" />
            <span className="text-lg font-semibold text-cyan-400">Drop links or .torrent files here to download</span>
            <span className="text-xs text-text-dim">Release to add download task</span>
          </div>
        </div>
      )}
      
      {/* Mobile Sidebar backdrop */}
      {showMobileSidebar && (
        <div 
          className="fixed inset-0 bg-slate-950/60 z-[60] md:hidden backdrop-blur-xs transition-opacity duration-300"
          onClick={() => setShowMobileSidebar(false)}
        />
      )}
      
      {/* Mobile Sidebar Drawer */}
      <aside 
        className={`fixed inset-y-0 left-0 w-64 bg-sidebar-bg border-r border-border-main z-[70] flex flex-col md:hidden transition-transform duration-300 transform ${
          showMobileSidebar ? 'translate-x-0' : '-translate-x-full'
        }`}
      >
        {renderSidebarContent(true)}
      </aside>

      {/* Desktop Sidebar */}
      <aside className="hidden md:flex w-64 bg-sidebar-bg border-r border-border-main flex-col shrink-0">
        {renderSidebarContent(false)}
      </aside>

      {/* Main Content */}
      <main className="flex-1 flex flex-col overflow-hidden relative bg-page-bg">
        
        {status === 'disconnected' && (
          <div
            className={`border-b px-4 py-2.5 flex items-center justify-between text-xs shrink-0 ${
              disconnectReason === 'aria2_restarting'
                ? 'bg-gradient-to-r from-amber-500/20 to-orange-500/20 border-amber-500/30 text-amber-200'
                : 'bg-gradient-to-r from-red-500/20 to-orange-500/20 border-red-500/30 text-red-200'
            }`}
          >
            <div className="flex items-center gap-2">
              {disconnectReason === 'aria2_restarting' ? (
                <RefreshCw className="w-4 h-4 text-amber-400 animate-spin" />
              ) : (
                <AlertCircle className="w-4 h-4 text-red-400 animate-pulse" />
              )}
              <span>
                {disconnectReason === 'aria2_restarting'
                  ? `aria2 đang khởi động lại. Tự động kết nối lại sau ${reconnectCountdown !== null ? reconnectCountdown : '...'} giây...`
                  : `Mất kết nối với server. Tự động kết nối lại sau ${reconnectCountdown !== null ? reconnectCountdown : '...'} giây...`}
              </span>
            </div>
            <button
              onClick={() => connect()}
              className="bg-red-500/20 hover:bg-red-500/30 border border-red-500/40 text-red-100 px-3 py-1 rounded transition-colors text-[10px] font-medium cursor-pointer"
            >
              Kết nối lại ngay
            </button>
          </div>
        )}

        {/* Top Header */}
        <header className="h-16 bg-sidebar-bg border-b border-border-main flex items-center justify-between px-4 md:px-8 shrink-0">
          <div className="flex items-center gap-2 md:gap-4">
            <button
              onClick={() => setShowMobileSidebar(true)}
              className="p-1.5 rounded-lg bg-input-bg border border-border-main text-text-dim hover:text-text-main md:hidden transition-colors cursor-pointer"
              title="Menu"
            >
              <Menu className="w-4.5 h-4.5" />
            </button>
            <h1 className="text-md md:text-lg font-semibold text-text-main capitalize">
              {activeTab === 'search' ? 'Search Torrents' : activeTab}
            </h1>
            <div className="hidden sm:block">
              {getStatusBadge()}
            </div>
            {diskSpace && (
              <span className="hidden md:inline-flex items-center gap-1.5 text-[10px] bg-slate-800/40 border border-slate-700/30 text-slate-300 px-2.5 py-1 rounded-full font-mono font-medium">
                <div className="w-1.5 h-1.5 rounded-full bg-cyan-400 animate-pulse" />
                <span>{formatBytes(diskSpace.free)} / {formatBytes(diskSpace.total)} free</span>
              </span>
            )}
            {selectedCategory !== 'all' && (
              <span className="hidden sm:inline-block text-[10px] bg-cyan-500/10 text-cyan-400 border border-cyan-500/20 px-2 py-0.5 rounded-full font-medium capitalize">
                {selectedCategory}
              </span>
            )}
          </div>
          
          {/* Action Buttons, Theme Toggle, & Search */}
          <div className="flex items-center gap-2 md:gap-3">
            <div className="relative w-28 sm:w-48 md:w-64">
              <Search className="w-3.5 h-3.5 text-text-dim absolute left-2.5 top-2.5" />
              <input 
                type="text" 
                placeholder="Search..." 
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                className="w-full bg-input-bg border border-border-main rounded-lg pl-8 pr-3 py-1.5 text-[11px] text-text-main placeholder-text-dim/60 focus:outline-none focus:border-cyan-500 transition-colors"
              />
            </div>

            {/* Theme Toggle */}
            <button 
              onClick={toggleTheme}
              className="p-1.5 md:p-2 rounded-lg bg-input-bg border border-border-main text-text-dim hover:text-text-main transition-colors cursor-pointer"
              title={theme === 'dark' ? 'Switch to Light Mode' : 'Switch to Dark Mode'}
            >
              {theme === 'dark' ? <Sun className="w-3.5 h-3.5 text-amber-400 animate-pulse" /> : <Moon className="w-3.5 h-3.5 text-indigo-500" />}
            </button>

            {authEnabled && (
              <button
                onClick={onLogout}
                className="flex items-center gap-1.5 px-2.5 py-1.5 rounded-lg bg-input-bg border border-border-main text-text-dim hover:text-rose-400 hover:border-rose-500/40 transition-colors text-xs font-medium cursor-pointer"
                title={`Đăng xuất (${username || 'admin'})`}
              >
                <LogOut className="w-3.5 h-3.5" />
                <span className="hidden lg:inline">Đăng xuất</span>
              </button>
            )}
            
            <button 
              onClick={() => {
                setModalInitialUris('');
                setModalInitialMode('link');
                setShowAddModal(true);
              }}
              className="bg-gradient-to-r from-cyan-500 to-blue-500 hover:from-cyan-600 hover:to-blue-600 text-white font-medium text-xs px-2.5 py-1.5 sm:px-3.5 sm:py-1.5 rounded-lg flex items-center gap-1.5 shadow-md shadow-cyan-500/10 transition-colors cursor-pointer"
            >
              <Plus className="w-3.5 h-3.5" />
              <span className="hidden sm:inline">New Download</span>
            </button>
          </div>
        </header>

        {/* Page Container */}
        <div className="flex-1 overflow-y-auto p-4 md:p-8 space-y-6 md:space-y-8">
          
          {activeTab === 'dashboard' && (
            <DashboardPage
              activeTasks={activeTasks}
              waitingTasks={waitingTasks}
              stoppedTasks={stoppedTasks}
              speedHistory={speedHistory}
            />
          )}

          {activeTab === 'downloads' && (
            <DownloadsPage
              activeTasks={activeTasks}
              waitingTasks={waitingTasks}
              stoppedTasks={stoppedTasks}
              searchQuery={searchQuery}
              selectedCategory={selectedCategory}
              setSelectedCategory={setSelectedCategory}
              categories={categories}
              pauseTask={pauseTask}
              resumeTask={resumeTask}
              handleInitiateRemove={handleInitiateRemove}
              setSelectedGid={setSelectedGid}
              selectedGid={selectedGid}
              retryTask={retryTask}
              setShowClearAllConfirm={setShowClearAllConfirm}
              setDeleteClearAllFiles={setDeleteClearAllFiles}
            />
          )}

          {activeTab === 'settings' && (
            <SettingsPanel
              globalOptions={globalOptions}
              updateGlobalOptions={updateGlobalOptions}
              fetchGlobalOptions={fetchGlobalOptions}
              connectionStatus={status}
            />
          )}

          {activeTab === 'search' && appConfig.features.search && (
            <SearchTorrentsPage
              addUri={addUri}
              addTorrent={addTorrent}
              showToast={showToast}
              jackettPublicUrl={appConfig.jackettPublicUrl}
            />
          )}

        </div>

        {/* Global speed indicator at bottom */}
        <footer className="h-12 bg-sidebar-bg border-t border-border-main flex items-center justify-between px-4 md:px-8 text-xs text-text-dim shrink-0 flex-shrink-0">
          <div className="flex items-center gap-3">
            <span className="flex items-center gap-1.5 font-semibold text-text-main">
              AriaZero
              <span className="text-[10px] bg-cyan-500/10 text-cyan-400 border border-cyan-500/20 px-1.5 py-0.5 rounded font-mono font-bold">
                {appConfig.version || 'v1.0.0'}
              </span>
            </span>
            <span className="hidden lg:inline text-[10px] text-text-dim/60 font-mono">Real-time Graphs • Task details drawer • Bandwidth scheduler</span>
          </div>
          
          {/* Sparklines */}
          <div className="flex items-center gap-4 md:gap-6">
            <div className="flex items-center gap-1.5 md:gap-2">
              <ArrowDown className="w-3.5 h-3.5 text-cyan-400" />
              <span>Down: {formatSpeed(globalStat.downloadSpeed)}</span>
              <div className="hidden sm:block ml-1 shrink-0 opacity-80 border border-border-main/40 rounded p-0.5 bg-page-bg/40">
                <Sparkline data={speedHistory?.down || []} color="#22d3ee" />
              </div>
            </div>
            <div className="flex items-center gap-1.5 md:gap-2">
              <ArrowUp className="w-3.5 h-3.5 text-emerald-400" />
              <span>Up: {formatSpeed(globalStat.uploadSpeed)}</span>
              <div className="hidden sm:block ml-1 shrink-0 opacity-80 border border-border-main/40 rounded p-0.5 bg-page-bg/40">
                <Sparkline data={speedHistory?.up || []} color="#34d399" />
              </div>
            </div>
          </div>
        </footer>

        {/* Sliding Task Details Drawer */}
        <TaskDetailsDrawer
          selectedTask={selectedTask}
          onClose={() => setSelectedGid(null)}
          taskPeers={taskPeers}
          taskServers={taskServers}
          retryTask={retryTask}
          changeTaskOption={changeTaskOption}
          getTaskOptions={getTaskOptions}
        />
      </main>

      {/* Reusable modals */}
      <ConfirmModal
        isOpen={taskToRemove !== null}
        onClose={() => setTaskToRemove(null)}
        onConfirm={handleConfirmRemove}
        title="Remove Download"
        message="Are you sure you want to remove this download task from the list?"
        taskName={taskToRemove ? getTaskName(taskToRemove) : ''}
        showCheckbox={taskToRemove ? getPathsToDelete(taskToRemove).length > 0 : false}
        checkboxLabel="Also delete downloaded files from disk"
        checkboxSublabel="Permanently removes files inside /downloads/"
        checkboxChecked={deleteFilesOnDisk}
        onCheckboxChange={setDeleteFilesOnDisk}
        warningMessage="Warning: This will permanently delete the downloaded files on your server's storage. This action cannot be undone."
        confirmText="Confirm Remove"
        loadingText="Deleting..."
        isLoading={isDeletingFiles}
      />

      <ConfirmModal
        isOpen={showClearAllConfirm}
        onClose={() => setShowClearAllConfirm(false)}
        onConfirm={handleConfirmClearAll}
        title="Clear History"
        message="Are you sure you want to clear all stopped and completed tasks from history?"
        showCheckbox={true}
        checkboxLabel="Also delete files for these tasks from disk"
        checkboxSublabel="Permanently removes files inside /downloads/"
        checkboxChecked={deleteClearAllFiles}
        onCheckboxChange={setDeleteClearAllFiles}
        warningMessage="Warning: This will permanently delete files for ALL history tasks. This action cannot be undone."
        confirmText="Confirm Clear"
        loadingText="Deleting..."
        isLoading={isClearingAll}
      />

      <AddDownloadModal
        isOpen={showAddModal}
        onClose={() => setShowAddModal(false)}
        onSubmit={handleAddSubmit}
        initialUris={modalInitialUris}
        initialMode={modalInitialMode}
      />

    </div>
  );
}

export default App;
