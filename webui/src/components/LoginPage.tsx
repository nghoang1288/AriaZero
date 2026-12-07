import React, { useEffect, useState } from 'react';
import { Lock, User, Eye, EyeOff, Sun, Moon, AlertCircle, Clock, ShieldCheck } from 'lucide-react';
import { apiFetch } from '../utils/api';

interface LoginPageProps {
  theme: 'dark' | 'light';
  toggleTheme: () => void;
  onLoginSuccess: (username: string) => void;
}

export default function LoginPage({ theme, toggleTheme, onLoginSuccess }: LoginPageProps) {
  const [username, setUsername] = useState('admin');
  const [password, setPassword] = useState('');
  const [showPassword, setShowPassword] = useState(false);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [rateLimitSeconds, setRateLimitSeconds] = useState(0);

  useEffect(() => {
    if (rateLimitSeconds <= 0) return;
    const timer = setInterval(() => {
      setRateLimitSeconds((prev) => (prev <= 1 ? 0 : prev - 1));
    }, 1000);
    return () => clearInterval(timer);
  }, [rateLimitSeconds]);

  const formatDuration = (secs: number): string => {
    const mins = Math.floor(secs / 60);
    const rem = secs % 60;
    if (mins <= 0) return `${rem}s`;
    return `${mins}m ${String(rem).padStart(2, '0')}s`;
  };

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (isSubmitting || rateLimitSeconds > 0) return;

    setErrorMessage(null);
    setIsSubmitting(true);

    try {
      const res = await apiFetch('/api/auth/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username: username.trim(), password }),
        skipAuthRedirect: true,
      });

      const data = await res.json().catch(() => ({} as { error?: string; username?: string }));

      if (res.ok) {
        onLoginSuccess(data.username || username.trim() || 'admin');
        return;
      }

      if (res.status === 429) {
        const retryHeader = res.headers.get('Retry-After');
        const parsed = retryHeader ? Number.parseInt(retryHeader, 10) : NaN;
        const waitSecs = Number.isFinite(parsed) && parsed > 0 ? parsed : 60;
        setRateLimitSeconds(waitSecs);
        setErrorMessage(data.error || 'Quá nhiều lần đăng nhập sai. Vui lòng thử lại sau.');
        return;
      }

      if (res.status === 401) {
        setErrorMessage(data.error || 'Tên đăng nhập hoặc mật khẩu không đúng.');
        return;
      }

      setErrorMessage(data.error || `Đăng nhập thất bại (HTTP ${res.status}).`);
    } catch {
      setErrorMessage('Không thể kết nối tới máy chủ AriaZero.');
    } finally {
      setIsSubmitting(false);
    }
  };

  return (
    <div
      className={`min-h-screen flex flex-col items-center justify-center px-4 py-8 font-sans relative overflow-hidden ${
        theme === 'light' ? 'theme-light bg-page-bg text-text-main' : 'bg-page-bg text-text-main'
      }`}
    >
      {/* Subtle Nordic Frost background glow */}
      <div className="pointer-events-none absolute -top-40 left-1/2 -translate-x-1/2 w-[520px] h-[520px] rounded-full bg-cyan-500/10 blur-3xl" />

      <div className="absolute top-4 right-4">
        <button
          type="button"
          onClick={toggleTheme}
          className="p-2 rounded-lg bg-card-bg border border-border-main text-text-dim hover:text-text-main transition-colors cursor-pointer"
          title={theme === 'dark' ? 'Switch to Light Mode' : 'Switch to Dark Mode'}
        >
          {theme === 'dark' ? <Sun className="w-4 h-4 text-amber-400" /> : <Moon className="w-4 h-4 text-indigo-500" />}
        </button>
      </div>

      <div className="w-full max-w-md bg-card-bg border border-border-main rounded-2xl p-7 shadow-2xl relative z-10">
        <div className="flex items-center gap-3 mb-6">
          <div className="bg-cyan-500/15 p-2.5 rounded-xl border border-cyan-500/30">
            <ShieldCheck className="w-6 h-6 text-cyan-400" />
          </div>
          <div>
            <h1 className="text-xl font-bold tracking-tight text-text-main">AriaZero</h1>
            <p className="text-xs text-text-dim">Đăng nhập để quản lý trình tải xuống</p>
          </div>
        </div>

        {(errorMessage || rateLimitSeconds > 0) && (
          <div className="mb-5 rounded-xl border border-red-500/30 bg-red-500/10 px-4 py-3 text-xs text-red-200 flex items-start gap-2.5">
            {rateLimitSeconds > 0 ? (
              <Clock className="w-4 h-4 text-amber-400 shrink-0 mt-0.5" />
            ) : (
              <AlertCircle className="w-4 h-4 text-red-400 shrink-0 mt-0.5" />
            )}
            <div className="space-y-1">
              {errorMessage && <p className="font-medium text-red-200">{errorMessage}</p>}
              {rateLimitSeconds > 0 && (
                <p className="text-amber-300 font-mono">
                  Vui lòng chờ {formatDuration(rateLimitSeconds)} trước khi thử lại.
                </p>
              )}
            </div>
          </div>
        )}

        <form onSubmit={handleSubmit} className="space-y-4">
          <div>
            <label htmlFor="login-username" className="block text-xs font-medium text-text-dim mb-1.5">
              Tên đăng nhập
            </label>
            <div className="relative">
              <User className="w-4 h-4 text-text-dim absolute left-3 top-1/2 -translate-y-1/2" />
              <input
                id="login-username"
                type="text"
                autoComplete="username"
                required
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                className="w-full bg-input-bg border border-border-main rounded-xl pl-9 pr-3.5 py-2.5 text-sm text-text-main placeholder-text-dim/60 focus:outline-none focus:border-cyan-500 transition-colors"
                placeholder="admin"
              />
            </div>
          </div>

          <div>
            <label htmlFor="login-password" className="block text-xs font-medium text-text-dim mb-1.5">
              Mật khẩu
            </label>
            <div className="relative">
              <Lock className="w-4 h-4 text-text-dim absolute left-3 top-1/2 -translate-y-1/2" />
              <input
                id="login-password"
                type={showPassword ? 'text' : 'password'}
                autoComplete="current-password"
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                className="w-full bg-input-bg border border-border-main rounded-xl pl-9 pr-10 py-2.5 text-sm text-text-main placeholder-text-dim/60 focus:outline-none focus:border-cyan-500 transition-colors"
                placeholder="Nhập mật khẩu..."
              />
              <button
                type="button"
                onClick={() => setShowPassword((prev) => !prev)}
                className="absolute right-3 top-1/2 -translate-y-1/2 text-text-dim hover:text-text-main transition-colors cursor-pointer"
                aria-label={showPassword ? 'Ẩn mật khẩu' : 'Hiện mật khẩu'}
              >
                {showPassword ? <EyeOff className="w-4 h-4" /> : <Eye className="w-4 h-4" />}
              </button>
            </div>
          </div>

          <button
            type="submit"
            disabled={isSubmitting || rateLimitSeconds > 0}
            className="w-full bg-gradient-to-r from-cyan-500 to-blue-500 hover:from-cyan-600 hover:to-blue-600 disabled:opacity-50 disabled:cursor-not-allowed text-white font-semibold text-sm py-2.5 rounded-xl shadow-md shadow-cyan-500/15 transition-all cursor-pointer"
          >
            {rateLimitSeconds > 0
              ? `Thử lại sau ${formatDuration(rateLimitSeconds)}`
              : isSubmitting
                ? 'Đang đăng nhập...'
                : 'Đăng nhập'}
          </button>
        </form>

        <p className="mt-5 text-[11px] text-text-dim text-center leading-relaxed">
          Mật khẩu mặc định (nếu chưa cấu hình <code className="text-cyan-400">ARIAZERO_PASSWORD</code>) được ghi một lần trong log khởi động của container.
        </p>
      </div>
    </div>
  );
}
