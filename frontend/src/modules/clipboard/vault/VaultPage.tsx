import { useEffect, useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { ArrowLeft, LockKeyhole, LogIn } from 'lucide-react';
import { useAuth } from '@/core/auth';
import { useToast } from '@/components/Toast';
import type { VaultState } from '../api.gen';
import { ChangePasswordModal } from './ChangePasswordModal';
import { clearVaultHandoff, consumeVaultHandoff } from './session';
import { VaultEditor } from './VaultEditor';
import { VaultList } from './VaultList';
import { VaultUnlockModal } from './VaultUnlockModal';

function VaultSession({ userId }: { userId: number }) {
  const { id } = useParams<{ id?: string }>();
  const navigate = useNavigate();
  const { showToast } = useToast();

  // Consume one-shot in-memory unlock handoff from ClipboardPage modal (zero flicker).
  const [session, setSession] = useState<{ state: VaultState; key: CryptoKey } | null>(() =>
    consumeVaultHandoff(userId),
  );
  const [changePassOpen, setChangePassOpen] = useState(false);

  // Ensure any stray handoff is cleared on unmount.
  useEffect(() => () => clearVaultHandoff(), []);

  // Prevent browser bfcache from restoring a previously unlocked vault view.
  useEffect(() => {
    const onPageShow = (e: PageTransitionEvent) => {
      if (e.persisted) window.location.reload();
    };
    window.addEventListener('pageshow', onPageShow);
    return () => window.removeEventListener('pageshow', onPageShow);
  }, []);

  if (session?.state.vault && id) {
    return (
      <VaultEditor
        box={session.state.vault.vault_id}
        id={id}
        secret={session.key}
        maxBytes={session.state.max_bytes}
      />
    );
  }

  if (session?.state.vault) {
    return (
      <>
        <VaultList
          box={session.state.vault.vault_id}
          secret={session.key}
          maxBytes={session.state.max_bytes}
          onChangePassword={() => setChangePassOpen(true)}
          onLock={() => {
            setSession(null);
            showToast('末影箱已锁定');
          }}
        />
        <ChangePasswordModal
          open={changePassOpen}
          box={session.state.vault}
          onClose={() => setChangePassOpen(false)}
          onChanged={(nextVault, nextKey) => {
            setSession((prev) =>
              prev ? { state: { ...prev.state, vault: nextVault }, key: nextKey } : prev,
            );
            setChangePassOpen(false);
            showToast('主密码已更新');
          }}
        />
      </>
    );
  }

  // Direct visit / refresh / manual lock: show the same minimalist unlock modal directly.
  return (
    <div className="space-y-5 pb-16">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="yd-page-title">末影箱</h1>
        <Link to="/clipboard" className="yd-btn-secondary h-9 px-3.5">
          <ArrowLeft className="h-3.5 w-3.5" />
          返回剪切板
        </Link>
      </div>

      <VaultUnlockModal
        open
        onClose={() => navigate('/clipboard', { replace: true })}
        onUnlocked={(state, key) => setSession({ state, key })}
      />
    </div>
  );
}

export default function VaultPage() {
  const { user, openLoginModal } = useAuth();

  if (!user) {
    return (
      <div className="space-y-5 pb-16">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <h1 className="yd-page-title">末影箱</h1>
          <Link to="/clipboard" className="yd-btn-secondary h-9 px-3.5">
            <ArrowLeft className="h-3.5 w-3.5" />
            返回剪切板
          </Link>
        </div>
        <div className="yd-empty py-14 px-6 space-y-3">
          <LockKeyhole className="mx-auto h-9 w-9 text-zinc-300" />
          <div className="text-sm font-medium text-zinc-600">登录后即可使用个人末影箱</div>
          <div className="pt-1">
            <button
              type="button"
              onClick={() => openLoginModal('请先登录 YukiDeck 账号以使用个人末影箱')}
              className="yd-btn-primary"
            >
              <LogIn className="h-3.5 w-3.5" />
              登录账号
            </button>
          </div>
        </div>
      </div>
    );
  }

  return <VaultSession key={user.id} userId={user.id} />;
}
