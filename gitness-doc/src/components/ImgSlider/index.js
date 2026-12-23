import { useState } from 'react';

const Chevron = ({ left }) => (
  <svg className="cwc-slider-chevron" viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    <path d={left ? 'm15 18-6-6 6-6' : 'm9 18 6-6-6-6'} />
  </svg>
);

// An image carousel, from cwmerch.eu: previous and next buttons, dots, a counter, and the arrow
// keys when it has the focus. The labels are given by the page, which is translated.
const ImgSlider = ({ items, path, print_label = false, previousLabel = 'Previous image', nextLabel = 'Next image' }) => {
  const [currentIndex, setCurrentIndex] = useState(0);
  const count = (items || []).length;
  if (count === 0) return null;

  const go = (i) => setCurrentIndex((i + count) % count);
  const current = items[currentIndex];

  const onKeyDown = (e) => {
    if (e.key === 'ArrowLeft') { e.preventDefault(); go(currentIndex - 1); }
    if (e.key === 'ArrowRight') { e.preventDefault(); go(currentIndex + 1); }
  };

  return (
    <figure className="cwc-slider" tabIndex={0} onKeyDown={onKeyDown} aria-roledescription="carousel">
      <div className="cwc-slider-frame">
        <img key={current.filename} className="cwc-slider-img" src={path + '/' + current.filename} alt={current.label} />
        {count > 1 && (
          <>
            <button type="button" className="cwc-slider-nav cwc-slider-prev" onClick={() => go(currentIndex - 1)} aria-label={previousLabel}>
              <Chevron left />
            </button>
            <button type="button" className="cwc-slider-nav cwc-slider-next" onClick={() => go(currentIndex + 1)} aria-label={nextLabel}>
              <Chevron />
            </button>
          </>
        )}
      </div>
      {(count > 1 || print_label) && (
        <figcaption className="cwc-slider-footer">
          {print_label ? <span className="cwc-slider-label">{current.label}</span> : <span />}
          {count > 1 && (
            <span className="cwc-slider-dots">
              {items.map((item, i) => (
                <button
                  key={item.filename + i}
                  type="button"
                  className={`cwc-slider-dot ${i === currentIndex ? 'is-active' : ''}`}
                  onClick={() => go(i)}
                  aria-label={`${i + 1} / ${count}`}
                  aria-current={i === currentIndex}
                />
              ))}
              <span className="cwc-slider-count">{currentIndex + 1} / {count}</span>
            </span>
          )}
        </figcaption>
      )}
    </figure>
  );
};

export default ImgSlider;
