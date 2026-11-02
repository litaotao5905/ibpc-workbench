/* 手机布局行为：底部 tab 已由 CSS 完成，这里负责会话页的整页切换、详情浮层和键盘避让。
   断点必须与 mobile.css 一致。桌面宽度下这些 class 不产生布局。 */
(function () {
  var MQ = '(max-width: 820px), (max-width: 932px) and (orientation: landscape) and (max-height: 500px)';
  var mq = window.matchMedia(MQ);

  function isPhone() {
    return mq.matches;
  }

  function syncSession() {
    var nameEl = document.getElementById('mUserName');
    var roleEl = document.getElementById('mUserRole');
    var hostEl = document.getElementById('mHostLine');
    var name = document.getElementById('sbUserName');
    var role = document.getElementById('sbAuthText');
    var host = document.getElementById('sbHostText');
    var branch = document.getElementById('sbBranchText');
    if (nameEl && name) nameEl.textContent = name.textContent || '未登录';
    if (roleEl && role) {
      roleEl.textContent = role.textContent || '';
      roleEl.className = 'm-session-role ' + (role.className || '');
    }
    if (hostEl) {
      var hostText = host ? host.textContent.trim() : '';
      var branchText = branch ? branch.textContent.trim() : '';
      hostEl.textContent = hostText ? (hostText + (branchText ? ' · ' + branchText : '')) : '';
    }
  }

  function showChat() {
    document.body.classList.add('m-conv-chat');
    document.body.classList.remove('m-conv-detail');
    if (!isPhone()) return;
    var stream = document.getElementById('messageStream');
    if (stream) stream.scrollTop = stream.scrollHeight;
  }

  function showList() {
    document.body.classList.remove('m-conv-chat', 'm-conv-detail');
  }

  function detailSide() {
    return document.getElementById('convTaskDetailSidebar');
  }

  function closeDetailSheet() {
    document.body.classList.remove('m-conv-detail');
  }

  function enterPhone() {
    document.body.classList.add('is-phone');
    var side = detailSide();
    var btn = document.getElementById('btnToggleDetailSidebar');
    if (side && !side.dataset.phoneReady) {
      side.dataset.desktopOpen = side.classList.contains('collapsed') ? '0' : '1';
      side.classList.add('collapsed');
      if (btn) btn.classList.remove('active');
      side.dataset.phoneReady = '1';
    }
    document.body.classList.remove('m-conv-detail');
    var activeTab = document.querySelector('.settings-tab-btn.active');
    if (activeTab && activeTab.classList.contains('admin-only')) {
      var devTab = document.querySelector('.settings-tab-btn[data-tab="developer"]');
      if (devTab) devTab.click();
    }
    syncSession();
  }

  function leavePhone() {
    document.body.classList.remove('is-phone', 'm-conv-detail', 'm-kb');
    var side = detailSide();
    var btn = document.getElementById('btnToggleDetailSidebar');
    if (side && side.dataset.phoneReady) {
      if (side.dataset.desktopOpen === '1') {
        side.classList.remove('collapsed');
        if (btn) btn.classList.add('active');
      } else {
        side.classList.add('collapsed');
        if (btn) btn.classList.remove('active');
      }
      delete side.dataset.phoneReady;
    }
    document.documentElement.style.removeProperty('--vvh');
    document.documentElement.style.removeProperty('--vvtop');
    document.documentElement.style.removeProperty('--kb');
  }

  function applyMode() {
    if (isPhone()) enterPhone();
    else leavePhone();
  }

  function syncViewport() {
    var vv = window.visualViewport;
    if (!vv || !isPhone()) {
      document.body.classList.remove('m-kb');
      return;
    }
    var overlap = Math.max(0, window.innerHeight - vv.height - vv.offsetTop);
    document.documentElement.style.setProperty('--vvh', vv.height + 'px');
    document.documentElement.style.setProperty('--vvtop', vv.offsetTop + 'px');
    document.documentElement.style.setProperty('--kb', overlap + 'px');
    document.body.classList.toggle('m-kb', overlap > 80);
  }

  function bind() {
    var sessionBtn = document.getElementById('mSessionBtn');
    if (sessionBtn) {
      sessionBtn.addEventListener('click', function () {
        var tab = document.querySelector('.sidebar-menu .nav-item[data-view="settings"]');
        if (tab) tab.click();
      });
    }
    var logout = document.getElementById('mBtnLogout');
    if (logout) {
      logout.addEventListener('click', function () {
        var btn = document.getElementById('btnLogout');
        if (btn) btn.click();
      });
    }
    var back = document.getElementById('mBackToThreads');
    if (back) back.addEventListener('click', showList);

    var closeDetail = document.getElementById('mCloseDetail');
    var toggle = document.getElementById('btnToggleDetailSidebar');
    if (closeDetail) closeDetail.addEventListener('click', closeDetailSheet);
    if (toggle) {
      // 捕获阶段拦住原按钮：它的开合状态是给桌面侧栏用的，手机改由浮层 class 控制
      toggle.addEventListener('click', function (e) {
        if (!isPhone()) return;
        e.preventDefault();
        e.stopImmediatePropagation();
        if (!document.body.classList.contains('m-conv-chat')) return;
        document.body.classList.toggle('m-conv-detail');
      }, true);
    }

    document.querySelectorAll('.sidebar-menu .nav-item').forEach(function (btn) {
      btn.addEventListener('click', function () {
        if (!isPhone()) return;
        if (btn.dataset.view === 'conversations') showList();
        else document.body.classList.remove('m-conv-detail');
      });
    });

    document.addEventListener('click', function (e) {
      if (!isPhone() || !document.body.classList.contains('m-conv-detail')) return;
      if (e.target === document.body) closeDetailSheet();
    });

    document.addEventListener('keydown', function (e) {
      if (e.key !== 'Escape' || !document.body.classList.contains('m-conv-detail')) return;
      closeDetailSheet();
    });

    document.addEventListener('focusin', function (e) {
      if (!isPhone()) return;
      var t = e.target;
      if (!t || !t.matches || !t.matches('input, textarea, select')) return;
      window.setTimeout(function () {
        syncViewport();
        if (typeof t.scrollIntoView === 'function') {
          t.scrollIntoView({ block: 'center', inline: 'nearest' });
        }
      }, 280);
    });

    if (window.visualViewport) {
      window.visualViewport.addEventListener('resize', syncViewport);
      window.visualViewport.addEventListener('scroll', syncViewport);
    }
    window.addEventListener('orientationchange', function () {
      window.setTimeout(function () {
        applyMode();
        syncViewport();
      }, 200);
    });

    if (mq.addEventListener) mq.addEventListener('change', applyMode);
    else if (mq.addListener) mq.addListener(applyMode);

    applyMode();
  }

  window.ibpcMobile = {
    isPhone: isPhone,
    syncSession: syncSession,
    showChat: showChat,
    showList: showList
  };

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', bind);
  else bind();
})();
