/* Cancels a pinch zoom on iPhone and iPad, where Safari ignores
   user-scalable=no in the viewport meta. gesturestart is the event Safari
   fires when a pinch starts. Safari on a Mac fires it for a trackpad pinch
   too, so the script also checks for a touch screen.

   A pinch inside the lightbox is left alone, because the lightbox zooms the
   photo itself. */
(function () {
  if (!('ongesturestart' in window) || navigator.maxTouchPoints === 0) return;

  const insideLightbox = (event) => event.target instanceof Element && event.target.closest('#lightbox') !== null;

  document.addEventListener('gesturestart', (event) => {
    if (!insideLightbox(event)) event.preventDefault();
  });

  // passive: false, because a touchmove listener on the document is passive by
  // default and cannot cancel the pinch. This listener makes every scroll on
  // the page wait for the main thread.
  document.addEventListener(
    'touchmove',
    (event) => {
      if (event.touches.length > 1 && !insideLightbox(event)) event.preventDefault();
    },
    { passive: false },
  );
})();
