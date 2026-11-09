(function () {
    'use strict';

    const overlay = document.getElementById('security-breach-overlay');
    const reasonText = document.getElementById('breach-reason-text');
    const killswitchOverlay = document.getElementById('killswitch-overlay');
    const killswitchMsg = document.getElementById('killswitch-msg');
    let breachActive = false;
    let killSwitchActive = false;

    function triggerServerLockNotice(reason) {
        breachActive = true;
        document.documentElement.classList.add('system-frozen');
        if (reasonText) reasonText.textContent = reason || 'تم تعليق هذا الفرع من الإدارة المركزية.';
        if (overlay) overlay.classList.remove('hidden');
    }

    function restoreActiveState(isServerConfirmed = false) {
        if (!isServerConfirmed) return false;
        breachActive = false;
        killSwitchActive = false;
        document.documentElement.classList.remove('system-frozen', 'system-terminated');
        if (overlay) overlay.classList.add('hidden');
        if (killswitchOverlay) killswitchOverlay.classList.add('hidden');
        localStorage.removeItem('qx716_lockdown');
        sessionStorage.removeItem('qx716_lockdown');
        return true;
    }

    function triggerKillSwitchUI(reason) {
        killSwitchActive = true;
        document.documentElement.classList.add('system-terminated');
        if (killswitchMsg) {
            killswitchMsg.textContent = reason || 'تم تعطيل هذا الفرع بقرار الإدارة المركزية.';
        }
        if (killswitchOverlay) killswitchOverlay.classList.remove('hidden');
        document.querySelectorAll('.modal-bd').forEach(modal => {
            modal.style.display = 'none';
        });
        document.getElementById('drawer')?.classList.remove('open');
    }

    window.SecurityEngine = {
        isShieldActive: () => false,
        triggerBreach: triggerServerLockNotice,
        triggerKillSwitchUI,
        restoreActiveState,
        isBreachActive: () => breachActive,
        isKillSwitchActive: () => killSwitchActive
    };
})();
