/* The lightbox on a photo's page. Pressing the photo opens the dialog with
   id lightbox instead of following the link to the full image. The zoom and
   pan are a CSS transform on the dialog's image.

   With a mouse, a click on the photo zooms in on the point clicked, a drag
   pans the zoomed photo and a click without a drag zooms back out. A click on
   the black around the photo closes the lightbox. A trackpad pinch, or the
   scroll wheel with Ctrl held, zooms on the pointer. Scrolling pans the
   zoomed photo.

   With a finger, a pinch zooms, one finger pans the zoomed photo and a double
   tap zooms in on the point tapped or back out.

   A pan or pinch past the photo's edges or zoom limits moves the photo less
   than the pointer and springs back on release. A pan released while moving
   glides on and slows to a stop.

   At the fitted size a drag moves the photo and fades the black as it goes
   down. Released far enough down, or flicked down, it closes the lightbox.

   Opening the lightbox pushes a history entry with the same URL. Back from
   that entry closes the dialog. When anything else closes it, the script
   calls history.back(). The next Back then goes to the page before the
   photo's page. */
(function () {
  const link = document.getElementById('photo-link');
  const dialog = document.getElementById('lightbox');
  if (!link || !dialog) return;
  const img = dialog.querySelector('img');
  const closeButton = dialog.querySelector('button');

  const maxScale = 4;
  // A press that moves less than tapSlop pixels is a click or a tap. Two taps
  // less than doubleTapMs milliseconds and doubleTapSlop pixels apart are a
  // double tap.
  const tapSlop = 10;
  const doubleTapMs = 300;
  const doubleTapSlop = 30;
  // A drag at the fitted size closes the lightbox when it is released more
  // than closeAfter pixels down, or moving down faster than flickSpeed pixels
  // per millisecond.
  const closeAfter = 80;
  const flickSpeed = 0.5;
  // Past an edge or a zoom limit, a pan or pinch has stretch times its usual
  // effect.
  const stretch = 0.35;
  // A pan released while moving goes on by its speed at release times glideMs.
  // The stylesheet's transition slows it to a stop.
  const glideMs = 200;

  // scale is the zoom, where 1 is the fitted size. x and y are the image's
  // translate in pixels. The fitted image is centred and scales from its own
  // centre, so x and y are its offset from the centre of the dialog. fade is
  // the opacity of the black behind it.
  let scale = 1;
  let x = 0;
  let y = 0;
  let fade = 1;

  // pointers holds the clientX and clientY of each pointer pressed on the
  // dialog, keyed by pointerId.
  const pointers = new Map();
  // gesture is the press in progress, from the first pointer down to the last
  // one up, or null. scale, x, y and points are the zoom, offset and pointer
  // positions a move is measured from. They are taken again whenever a finger
  // is added or lifted. pinched is true once two pointers have been down
  // together. onImage and fitted are true when the press began on the photo
  // and at the fitted size. moved is the farthest the pointer has moved in
  // pixels. focus is the last midpoint of a pinch, as an offset from the
  // centre of the dialog.
  let gesture = null;
  // samples holds the last 100ms of positions of a one-pointer drag, for its
  // speed at release.
  let samples = [];
  // lastTap is the time and position of the last tap, for spotting a double
  // tap, or null.
  let lastTap = null;

  // paint sets the transform and the black's opacity. It sets lightbox--zoomed
  // on the dialog while the photo is zoomed, for the grab cursor.
  const paint = () => {
    img.style.transform = 'translate(' + x + 'px, ' + y + 'px) scale(' + scale + ')';
    dialog.style.backgroundColor = fade < 1 ? 'rgba(0, 0, 0, ' + fade + ')' : '';
    dialog.classList.toggle('lightbox--zoomed', scale > 1);
  };

  // moving(true) turns the transitions off while a pointer, the wheel or a
  // trackpad pinch moves the photo. Both calls also end a glide's slower
  // transition.
  const moving = (on) => {
    dialog.classList.toggle('lightbox--moving', on);
    dialog.classList.remove('lightbox--glide');
  };

  // bounds is how far the photo can move each way from the centre at zoom s
  // before an edge comes inside the dialog. It is 0 on a side where the photo
  // is narrower than the dialog.
  const bounds = (s) => ({
    x: Math.max(0, (img.offsetWidth * s - dialog.clientWidth) / 2),
    y: Math.max(0, (img.offsetHeight * s - dialog.clientHeight) / 2),
  });

  // resist returns value with any part beyond limit or -limit multiplied by
  // stretch.
  const resist = (value, limit) => {
    if (value > limit) return limit + (value - limit) * stretch;
    if (value < -limit) return -limit + (value + limit) * stretch;
    return value;
  };

  // clamp puts the zoom back between 1 and maxScale and the offset back
  // inside bounds.
  const clamp = () => {
    scale = Math.min(maxScale, Math.max(1, scale));
    const limit = bounds(scale);
    x = Math.min(limit.x, Math.max(-limit.x, x));
    y = Math.min(limit.y, Math.max(-limit.y, y));
  };

  // centre returns a point's offset from the centre of the dialog.
  const centre = (point) => {
    const box = dialog.getBoundingClientRect();
    return { x: point.x - box.left - box.width / 2, y: point.y - box.top - box.height / 2 };
  };

  // zoomTo sets the zoom to next and moves the photo so the point of the
  // photo under from, at start's zoom and offset, is now under to. from and
  // to are offsets from the centre of the dialog.
  const zoomTo = (next, from, to, start) => {
    scale = next;
    const ratio = scale / start.scale;
    x = to.x - ratio * (from.x - start.x);
    y = to.y - ratio * (from.y - start.y);
  };

  // stepScale is the zoom a click or a double tap goes to. It is one photo
  // pixel per CSS pixel, held between 2 and 3, because zooming further only
  // blurs the photo.
  const stepScale = () => Math.max(2, Math.min(3, img.naturalWidth / img.offsetWidth || 1));

  // toggleZoom zooms a fitted photo to stepScale on point, and returns a
  // zoomed photo to the fitted size.
  const toggleZoom = (point) => {
    if (scale > 1) {
      scale = 1;
      x = 0;
      y = 0;
      return;
    }
    const at = centre(point);
    zoomTo(stepScale(), at, at, { scale, x, y });
    clamp();
  };

  const reset = () => {
    scale = 1;
    x = 0;
    y = 0;
    fade = 1;
    pointers.clear();
    gesture = null;
    samples = [];
    lastTap = null;
    moving(false);
    paint();
  };

  // readTransform sets scale, x and y from the image's computed transform.
  // During a transition that is where the photo is on screen, so a press
  // stops it there instead of at the transition's end. It runs before
  // lightbox--moving is set, because turning the transition off jumps the
  // photo to the end.
  const readTransform = () => {
    const shown = getComputedStyle(img).transform;
    if (shown === 'none') return;
    const matrix = new DOMMatrix(shown);
    scale = matrix.a;
    x = matrix.e;
    y = matrix.f;
  };

  const startGesture = (onImage) => {
    const points = [...pointers.values()];
    gesture = {
      scale,
      x,
      y,
      points,
      pinched: Boolean(gesture && gesture.pinched) || points.length > 1,
      onImage: gesture ? gesture.onImage : onImage,
      fitted: gesture ? gesture.fitted : scale <= 1,
      moved: gesture ? gesture.moved : 0,
      focus: gesture ? gesture.focus : null,
    };
    samples = [];
  };

  const midpoint = (a, b) => ({ x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 });
  const distance = (a, b) => Math.hypot(a.x - b.x, a.y - b.y);

  const sample = (point) => {
    const at = performance.now();
    samples.push({ at, x: point.x, y: point.y });
    while (samples.length > 2 && at - samples[0].at > 100) samples.shift();
  };

  // speed is the drag's speed in pixels per millisecond over its last 100ms.
  // It is 0 when the pointer stopped before it was released.
  const speed = () => {
    const first = samples[0];
    const last = samples[samples.length - 1];
    if (!first || first === last || performance.now() - last.at > 100) return { x: 0, y: 0 };
    const elapsed = last.at - first.at;
    return { x: (last.x - first.x) / elapsed, y: (last.y - first.y) / elapsed };
  };

  dialog.addEventListener('pointerdown', (event) => {
    if (event.target.closest('button')) return;
    if (event.pointerType === 'mouse' && event.button !== 0) return;
    if (pointers.size === 0) {
      gesture = null;
      readTransform();
    } else if (gesture.fitted && !gesture.pinched) {
      // A second finger during a drag at the fitted size starts a pinch from
      // 1x. The black is made opaque again because a pinch never changes it.
      scale = 1;
      fade = 1;
    }
    moving(true);
    pointers.set(event.pointerId, { x: event.clientX, y: event.clientY });
    dialog.setPointerCapture(event.pointerId);
    startGesture(event.target === img);
    paint();
  });

  dialog.addEventListener('pointermove', (event) => {
    if (!gesture || !pointers.has(event.pointerId)) return;
    pointers.set(event.pointerId, { x: event.clientX, y: event.clientY });
    const points = [...pointers.values()];
    if (points.length >= 2) {
      const [a, b] = gesture.points;
      const from = centre(midpoint(a, b));
      const to = centre(midpoint(points[0], points[1]));
      let next = gesture.scale * (distance(points[0], points[1]) / distance(a, b));
      if (next > maxScale) next = maxScale + (next - maxScale) * stretch;
      if (next < 1) next = 1 - (1 - next) * stretch;
      zoomTo(next, from, to, gesture);
      const limit = bounds(scale);
      x = resist(x, limit.x);
      y = resist(y, limit.y);
      gesture.focus = to;
      gesture.moved = Infinity;
    } else {
      const dx = points[0].x - gesture.points[0].x;
      const dy = points[0].y - gesture.points[0].y;
      gesture.moved = Math.max(gesture.moved, Math.hypot(dx, dy));
      sample(points[0]);
      if (gesture.fitted && !gesture.pinched) {
        // The photo follows the pointer. Pulled down, it shrinks by up to a
        // quarter and the black fades out over half the dialog's height.
        x = gesture.x + dx;
        y = gesture.y + dy;
        const pulled = Math.max(0, y) / dialog.clientHeight;
        scale = 1 - Math.min(0.25, pulled / 2);
        fade = 1 - Math.min(1, pulled * 2);
      } else {
        const limit = bounds(scale);
        x = resist(gesture.x + dx, limit.x);
        y = resist(gesture.y + dy, limit.y);
      }
    }
    paint();
  });

  const release = (event) => {
    if (!pointers.has(event.pointerId)) return;
    pointers.delete(event.pointerId);
    if (pointers.size > 0) {
      startGesture();
      return;
    }
    const done = gesture;
    const velocity = speed();
    gesture = null;
    samples = [];
    moving(false);
    if (event.type === 'pointercancel') {
      // pointercancel means the browser took the pointer while it was down.
      // The photo goes back into place without closing the lightbox or
      // gliding.
      fade = 1;
      if (done.fitted && !done.pinched) {
        scale = 1;
        x = 0;
        y = 0;
      } else {
        clamp();
      }
    } else if (!done.pinched && done.moved < tapSlop) {
      scale = done.scale;
      x = done.x;
      y = done.y;
      fade = 1;
      if (event.pointerType === 'mouse') {
        if (!done.onImage) {
          dialog.close();
          return;
        }
        toggleZoom({ x: event.clientX, y: event.clientY });
      } else if (doubleTap({ x: event.clientX, y: event.clientY })) {
        toggleZoom({ x: event.clientX, y: event.clientY });
      } else {
        // A tap during a spring-back stopped the photo partway, possibly below
        // 1x or past an edge.
        clamp();
      }
    } else if (done.fitted && !done.pinched) {
      if (y > closeAfter || (velocity.y > flickSpeed && y > tapSlop)) {
        dialog.close();
        return;
      }
      scale = 1;
      x = 0;
      y = 0;
      fade = 1;
    } else if (done.pinched) {
      fade = 1;
      if (scale > maxScale) zoomTo(maxScale, done.focus, done.focus, { scale, x, y });
      clamp();
    } else {
      x += velocity.x * glideMs;
      y += velocity.y * glideMs;
      clamp();
      dialog.classList.add('lightbox--glide');
    }
    paint();
  };
  dialog.addEventListener('pointerup', release);
  dialog.addEventListener('pointercancel', release);

  // doubleTap records a tap and reports whether it is the second of a double
  // tap.
  const doubleTap = (point) => {
    const now = performance.now();
    const double = lastTap && now - lastTap.at < doubleTapMs && distance(point, lastTap.point) < doubleTapSlop;
    lastTap = double ? null : { at: now, point };
    return double;
  };

  // A wheel event with ctrlKey set is a trackpad pinch in Chrome and Firefox,
  // or the wheel with Ctrl held. Every wheel event is cancelled so the page
  // neither scrolls nor zooms. deltaMode 1 counts lines and 2 pages.
  let wheelEnd = 0;
  dialog.addEventListener(
    'wheel',
    (event) => {
      event.preventDefault();
      if (pointers.size > 0) return;
      const unit = event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? dialog.clientHeight : 1;
      if (event.ctrlKey) {
        const at = centre({ x: event.clientX, y: event.clientY });
        const next = Math.min(maxScale, Math.max(1, scale * Math.exp(-event.deltaY * unit * 0.01)));
        zoomTo(next, at, at, { scale, x, y });
      } else if (scale > 1) {
        x -= event.deltaX * unit;
        y -= event.deltaY * unit;
      } else {
        return;
      }
      clamp();
      moving(true);
      clearTimeout(wheelEnd);
      wheelEnd = setTimeout(() => moving(false), 150);
      paint();
    },
    { passive: false },
  );

  // Safari on a Mac reports a trackpad pinch as gesture events instead of
  // wheel events. On an iPhone it sends them alongside the pointer events of a
  // pinch, so they are ignored while a pointer is down. They are always
  // cancelled because otherwise Safari zooms the page.
  let pinchStart = null;
  dialog.addEventListener('gesturestart', (event) => {
    event.preventDefault();
    pinchStart = pointers.size === 0 ? { scale, x, y } : null;
  });
  dialog.addEventListener('gesturechange', (event) => {
    event.preventDefault();
    if (!pinchStart || pointers.size > 0) return;
    const at = centre({ x: event.clientX, y: event.clientY });
    zoomTo(Math.min(maxScale, Math.max(1, pinchStart.scale * event.scale)), at, at, pinchStart);
    clamp();
    moving(true);
    paint();
  });
  dialog.addEventListener('gestureend', (event) => {
    event.preventDefault();
    pinchStart = null;
    moving(false);
  });

  // goingBack is true from the close listener's history.back() until its
  // popstate arrives. history.back() is asynchronous. A press on the photo in
  // that time sets reopen instead of pushing a new entry, because the late
  // popstate would otherwise close the dialog it opened.
  let goingBack = false;
  let reopen = false;

  // open shows the lightbox and focuses Close. push is false when the
  // lightbox's history entry is already the current one, after Forward. Focus
  // is set here rather than with autofocus, because WebKit focuses the dialog
  // itself on showModal.
  const open = (push) => {
    if (dialog.open) return;
    if (push) history.pushState({ lightbox: true }, '');
    reset();
    dialog.showModal();
    closeButton.focus();
  };

  // A click with a modifier key, or with a button other than the main one,
  // still opens the full image in a new tab or window.
  link.addEventListener('click', (event) => {
    if (event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    event.preventDefault();
    if (goingBack) {
      reopen = true;
      return;
    }
    open(true);
  });

  // When Back closed the dialog, the current entry is already the photo's
  // page and history.state.lightbox is unset.
  dialog.addEventListener('close', () => {
    reset();
    link.focus();
    if (history.state && history.state.lightbox) {
      goingBack = true;
      history.back();
    }
  });

  // Forward onto the lightbox's entry opens the dialog again. The popstate
  // caused by the close listener's history.back() opens it only when the
  // photo was pressed in the meantime.
  window.addEventListener('popstate', (event) => {
    if (goingBack) {
      goingBack = false;
      if (reopen) {
        reopen = false;
        open(true);
      }
      return;
    }
    const lightbox = Boolean(event.state && event.state.lightbox);
    if (lightbox) open(false);
    else if (dialog.open) dialog.close();
  });

  // After a reload on the lightbox's entry the page loads with the dialog
  // closed. Clearing the state stops a later close calling history.back().
  if (history.state && history.state.lightbox) history.replaceState(null, '');

  // A rotation or resize changes the fitted size. The offset is clamped to it
  // again.
  window.addEventListener('resize', () => {
    if (!dialog.open) return;
    clamp();
    paint();
  });
})();
