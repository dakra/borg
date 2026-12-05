;;; borg.el --- The Queen's side of borg  -*- lexical-binding: t; -*-

;; Version: 0.1.0
;; Package-Requires: ((emacs "29.1"))
;; Keywords: tools, processes

;;; Commentary:

;; borg runs coding-agent sessions as drones in Rex terminals and passes
;; mail between them.  It wakes a resting drone that has mail by typing a
;; line into its terminal.
;;
;; `borg-presence-mode' tells borg which drone's terminal you are in, so
;; that it types nothing there: the mail waits until you prompt that drone
;; yourself, or leave its terminal.  It needs the `borg' program on your
;; `exec-path', and rexel for the terminals.

;;; Code:

(declare-function rexel-block-id "ext:rexel" (&optional buffer))

(defgroup borg nil
  "Work through several coding-agent sessions at once."
  :group 'tools
  :prefix "borg-")

(defcustom borg-program "borg"
  "The borg program."
  :type 'string)

(defcustom borg-presence-idle 300
  "Seconds without input after which you count as away from every terminal."
  :type 'natnum)

(defconst borg--presence-beat 30
  "Seconds between presence reports while you stay in one terminal.
borg forgets a report after 90 seconds.")

(defvar borg--presence-reported nil
  "The Rex block last reported to borg; nil for no terminal.")

(defvar borg--presence-timer nil)

(defvar borg--presence-process nil
  "The borg process that carries a presence report, while it runs.")

(defun borg--presence-block ()
  "Return the Rex block of the terminal you are in, or nil."
  (let ((idle (current-idle-time)))
    (and (frame-focus-state)
         (not (and idle (> (float-time idle) borg-presence-idle)))
         (fboundp 'rexel-block-id)
         (rexel-block-id
          (window-buffer (or (minibuffer-selected-window) (selected-window)))))))

(defun borg--presence-send (block)
  "Tell borg that you are in the terminal with the Rex BLOCK; nil for none.
One report runs at a time, so that borg gets them in order: a report made
while another runs is sent when that one ends, if it still holds."
  (setq borg--presence-reported block)
  (unless (process-live-p borg--presence-process)
    (setq borg--presence-process
          (ignore-error file-missing
            (make-process
             :name "borg-presence"
             :command (list borg-program "presence" (or block "--none"))
             :connection-type 'pipe
             :noquery t
             :sentinel (lambda (process _event)
                         (unless (or (process-live-p process)
                                     (equal block borg--presence-reported))
                           (borg--presence-send borg--presence-reported))))))))

(defun borg--presence-changed (&rest _)
  "Report the terminal you are in, if it is another one than last reported."
  (let ((block (borg--presence-block)))
    (unless (equal block borg--presence-reported)
      (borg--presence-send block))))

(defun borg--presence-back ()
  "Report the terminal you are in, on your first command after a beat."
  (remove-hook 'pre-command-hook #'borg--presence-back)
  (borg--presence-changed))

(defun borg--presence-beat ()
  "Report the terminal you are in again, so that borg keeps the report.
When you are in none, your next command reports where you are: no window
changes when you come back to the keyboard."
  (let ((block (borg--presence-block)))
    (when (or block borg--presence-reported)
      (borg--presence-send block))
    (unless block
      (add-hook 'pre-command-hook #'borg--presence-back))))

;;;###autoload
(define-minor-mode borg-presence-mode
  "Tell borg which drone's terminal you are in.
borg types nothing into that terminal: mail for its drone waits until you
prompt the drone yourself, select another window, leave Emacs, or stay
without input for `borg-presence-idle' seconds."
  :global t
  :group 'borg
  (remove-hook 'window-selection-change-functions #'borg--presence-changed)
  (remove-hook 'window-buffer-change-functions #'borg--presence-changed)
  (remove-function after-focus-change-function #'borg--presence-changed)
  (remove-hook 'pre-command-hook #'borg--presence-back)
  (when borg--presence-timer
    (cancel-timer borg--presence-timer)
    (setq borg--presence-timer nil))
  (cond
   (borg-presence-mode
    (unless (executable-find borg-program)
      (setq borg-presence-mode nil)
      (user-error "The program `%s' is not on `exec-path'" borg-program))
    (add-hook 'window-selection-change-functions #'borg--presence-changed)
    (add-hook 'window-buffer-change-functions #'borg--presence-changed)
    (add-function :after after-focus-change-function #'borg--presence-changed)
    (setq borg--presence-timer
          (run-with-timer borg--presence-beat borg--presence-beat #'borg--presence-beat))
    (borg--presence-send (borg--presence-block)))
   (borg--presence-reported
    (borg--presence-send nil))))

(provide 'borg)
;;; borg.el ends here
