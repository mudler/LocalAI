import { useRef, useState, useEffect, useCallback, useId } from 'react'
import Popover from './Popover'
import Icon from './Icon'
import { Button } from './ui'

// ActionMenu renders a kebab (three-dot) button that opens a popover with a
// list of row actions. Replaces the inline cluster of icon buttons that made
// dense tables feel like a control panel — actions stay out of the way until
// the user reaches for them, the way Linear/Vercel/Notion handle row menus.
//
// Items shape:
//   { key, icon?, label, description?, onClick, danger?, disabled?, hidden?, shortcut?, checked?, testId? }
//   { divider: true }                       // visual separator
//   { type: 'badge', icon?, label }         // non-interactive badge row
//
// Hidden items are filtered out so callers can write conditional menus
// inline (`{ key: 'stop', visible: isRunning, ... }` style) without ternaries.
//
// Keyboard:
//   ArrowUp / ArrowDown  — move highlight (skipping dividers + badges)
//   Enter / Space        — activate
//   Escape               — close, return focus to trigger
//
// icon and triggerClassName restyle the kebab, for example as the chevron of
// a split button. triggerTabIndex takes the kebab out of the tab order (-1) for
// a list whose rows already carry the same actions in their detail.
//
// A menu button: pass `label` and the trigger is a kit Button with the label
// and a chevron (`buttonVariant`, `buttonIcon`, `buttonTestId` style it) in
// place of the kebab; `buttonIconOnly` draws it as a square icon button
// (`buttonIcon`, named by `triggerLabel`). `align="end"` lines the menu up with the right edge of
// the trigger. An item with `description` gets a second, quieter line. An item
// with `checked` (true or false) is one choice of a set: a menuitemradio with
// a check on the chosen one.
//
// A context menu: pass `at` ({ x, y, returnFocus }) instead of using the
// kebab. The menu opens at that point with no trigger while `at` is set, and
// onClose clears it; focus goes back to returnFocus. menuId sets the id of the
// menu, so the button that opens it can name it in aria-controls.
export default function ActionMenu({ items, ariaLabel = 'Actions', triggerLabel, compact = false, at, onClose, icon = 'more-vertical', triggerClassName = '', triggerTabIndex, menuId: menuIdProp, label, buttonVariant = 'secondary', buttonIcon, buttonIconOnly = false, buttonTestId, align = 'start' }) {
  const asButton = label !== undefined || buttonIconOnly
  const triggerRef = useRef(null)
  const pointRef = useRef(null)
  const menuId = useId()
  const [ownOpen, setOpen] = useState(false)
  const [activeIdx, setActiveIdx] = useState(-1)
  const controlled = at !== undefined
  const open = controlled ? !!at : ownOpen
  if (at) {
    pointRef.current = {
      getBoundingClientRect: () => ({ left: at.x, right: at.x, top: at.y, bottom: at.y, width: 0, height: 0 }),
      contains: () => false,
      focus: (opts) => at.returnFocus?.focus?.(opts),
    }
  }
  const onCloseRef = useRef(onClose)
  onCloseRef.current = onClose

  const interactive = (Array.isArray(items) ? items : []).filter(it => it && !it.divider && it.type !== 'badge' && !it.hidden)
  const visible = (Array.isArray(items) ? items : []).filter(it => it && !it.hidden)

  const close = useCallback(() => {
    setOpen(false)
    setActiveIdx(-1)
    if (controlled) onCloseRef.current?.()
  }, [controlled])

  // Move highlight to the first interactive item when opening, so keyboard
  // users land somewhere meaningful instead of having to arrow into the menu.
  useEffect(() => {
    if (open && activeIdx === -1 && interactive.length > 0) {
      setActiveIdx(0)
    }
  }, [open, activeIdx, interactive.length])

  // Before an item runs, focus goes back to the trigger at once. An item
  // that opens a dialog then records the trigger as the place to return to,
  // not the menu that is about to unmount.
  const settleFocus = () => {
    if (!controlled) triggerRef.current?.focus({ preventScroll: true })
  }

  const handleTriggerKeyDown = (e) => {
    if (e.key === 'ArrowDown' || e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      e.stopPropagation()
      setOpen(true)
    }
  }

  const handleMenuKeyDown = (e) => {
    if (e.key === 'Escape') {
      // Keep the same Escape press from also closing a surrounding inspector.
      e.preventDefault()
      e.stopPropagation()
      close()
    } else if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActiveIdx(i => Math.min(interactive.length - 1, (i < 0 ? -1 : i) + 1))
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActiveIdx(i => Math.max(0, (i < 0 ? interactive.length : i) - 1))
    } else if (e.key === 'Home') {
      e.preventDefault()
      setActiveIdx(0)
    } else if (e.key === 'End') {
      e.preventDefault()
      setActiveIdx(interactive.length - 1)
    } else if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault()
      const item = interactive[activeIdx]
      if (item && !item.disabled) {
        close()
        settleFocus()
        item.onClick?.(triggerRef.current)
      }
    }
  }

  if (interactive.length === 0 && !visible.some(it => it.type === 'badge')) {
    return null
  }

  return (
    <>
      {!controlled && asButton && (
        <Button
          ref={triggerRef}
          variant={buttonVariant}
          icon={buttonIcon}
          iconEnd={buttonIconOnly ? undefined : 'chevron-down'}
          className={triggerClassName || undefined}
          aria-haspopup="menu"
          aria-expanded={open}
          aria-label={triggerLabel}
          data-testid={buttonTestId}
          onClick={(e) => { e.stopPropagation(); setOpen(v => !v) }}
          onKeyDown={handleTriggerKeyDown}
        >
          {buttonIconOnly ? undefined : label}
        </Button>
      )}
      {!controlled && !asButton && <button
        ref={triggerRef}
        type="button"
        className={`action-menu__trigger${compact ? ' action-menu__trigger--compact' : ''}${open ? ' is-open' : ''}${triggerClassName ? ` ${triggerClassName}` : ''}`}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-label={triggerLabel || ariaLabel}
        tabIndex={triggerTabIndex}
        onClick={(e) => { e.stopPropagation(); setOpen(v => !v) }}
        onKeyDown={handleTriggerKeyDown}
      >
        <Icon name={icon} />
      </button>}
      <Popover anchor={controlled ? pointRef : triggerRef} open={open} onClose={close} ariaLabel={ariaLabel} align={align}>
        <div
          id={menuIdProp}
          role="menu"
          aria-label={ariaLabel}
          aria-activedescendant={activeIdx >= 0 ? `${menuId}-item-${activeIdx}` : undefined}
          className="action-menu"
          onKeyDown={handleMenuKeyDown}
          // Capture focus when the menu opens so arrow keys work without the
          // user clicking inside first. preventScroll: the popover is portaled
          // and positioned by the trigger rect, so focusing it must not scroll
          // the page (that yanked the view to the top before it was placed).
          tabIndex={-1}
          ref={el => { if (el && open) el.focus({ preventScroll: true }) }}
        >
          {visible.map((item, i) => {
            if (item.divider) {
              return <div key={`d-${i}`} className="action-menu__divider" role="separator" />
            }
            if (item.type === 'badge') {
              return (
                <div key={item.key || `b-${i}`} className="action-menu__badge" role="presentation">
                  {item.icon && <Icon name={item.icon} />}
                  <span>{item.label}</span>
                </div>
              )
            }
            const idx = interactive.indexOf(item)
            const active = idx === activeIdx
            return (
              <button
                key={item.key}
                id={`${menuId}-item-${idx}`}
                type="button"
                role={item.checked !== undefined ? 'menuitemradio' : 'menuitem'}
                aria-checked={item.checked !== undefined ? !!item.checked : undefined}
                tabIndex={-1}
                disabled={item.disabled}
                data-testid={item.testId}
                className={`action-menu__item${item.danger ? ' is-danger' : ''}${active ? ' is-active' : ''}${item.description ? ' action-menu__item--described' : ''}`}
                onMouseEnter={() => setActiveIdx(idx)}
                onClick={(e) => {
                  e.stopPropagation()
                  if (item.disabled) return
                  close()
                  settleFocus()
                  item.onClick?.(triggerRef.current)
                }}
              >
                {item.checked !== undefined
                  ? <Icon name="check" className={`action-menu__icon action-menu__check${item.checked ? '' : ' is-off'}`} />
                  : item.icon && <Icon name={item.icon} className="action-menu__icon" />}
                {item.description
                  ? (
                    <span className="action-menu__text">
                      <span className="action-menu__label">{item.label}</span>
                      <span className="action-menu__desc">{item.description}</span>
                    </span>
                  )
                  : <span className="action-menu__label">{item.label}</span>}
                {item.shortcut && <span className="action-menu__shortcut">{item.shortcut}</span>}
              </button>
            )
          })}
        </div>
      </Popover>
    </>
  )
}
