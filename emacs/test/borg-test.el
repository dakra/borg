;;; borg-test.el --- Tests for borg.el  -*- lexical-binding: t; -*-

;;; Code:

(require 'ert)
(require 'cl-lib)
(require 'borg)

(defvar borg-test--blocks nil
  "Alist of (BUFFER . BLOCK): the terminals of a test.")

(defmacro borg-test--with-presence (&rest body)
  "Run BODY with stubs for the terminals and the borg program.
In BODY, `sent' is the list of arguments borg was called with, newest
first, and `idle' and `focus' set how long you are idle and whether Emacs
has the focus."
  (declare (indent 0))
  `(let ((sent nil) (idle nil) (focus t)
         (borg-test--blocks nil)
         (borg--presence-reported nil)
         (borg--presence-process nil)
         (borg-presence-idle 300))
     (cl-letf (((symbol-function 'rexel-block-id)
                (lambda (&optional buffer)
                  (cdr (assq (or buffer (current-buffer)) borg-test--blocks))))
               ((symbol-function 'make-process)
                (lambda (&rest args) (push (cdr (plist-get args :command)) sent)))
               ((symbol-function 'current-idle-time)
                (lambda () (and idle (seconds-to-time idle))))
               ((symbol-function 'frame-focus-state) (lambda (&rest _) focus))
               ((symbol-function 'executable-find) (lambda (&rest _) "/bin/borg")))
       (unwind-protect
           (progn ,@body)
         (borg-presence-mode -1)))))

(ert-deftest borg-test-presence-follows-the-selected-window ()
  (borg-test--with-presence
    (with-temp-buffer
      (let ((terminal (current-buffer)))
        (push (cons terminal "block:1") borg-test--blocks)
        (borg-presence-mode 1)
        (should (equal sent '(("presence" "--none"))))
        (save-window-excursion
          (switch-to-buffer terminal)
          (borg--presence-changed)
          (should (equal (car sent) '("presence" "block:1")))
          ;; Nothing is reported while nothing changes.
          (borg--presence-changed (selected-frame))
          (should (= (length sent) 2)))
        (borg--presence-changed)
        (should (equal (car sent) '("presence" "--none")))))))

(ert-deftest borg-test-presence-is-kept-and-ends ()
  (borg-test--with-presence
    (with-temp-buffer
      (push (cons (current-buffer) "block:1") borg-test--blocks)
      (save-window-excursion
        (switch-to-buffer (current-buffer))
        (borg-presence-mode 1)
        (should (equal sent '(("presence" "block:1"))))
        (borg--presence-beat)
        (should (equal sent '(("presence" "block:1") ("presence" "block:1"))))
        ;; Away from the keyboard, and back: the first command reports.
        (setq idle 301)
        (borg--presence-beat)
        (should (equal (car sent) '("presence" "--none")))
        (borg--presence-beat)
        (should (= (length sent) 3))
        (setq idle nil)
        (run-hooks 'pre-command-hook)
        (should (equal (car sent) '("presence" "block:1")))
        (should-not (memq #'borg--presence-back pre-command-hook))
        (run-hooks 'pre-command-hook)
        (should (= (length sent) 4))
        ;; Emacs loses the focus.
        (setq focus nil)
        (borg--presence-changed)
        (should (equal (car sent) '("presence" "--none")))
        (setq focus t)
        (borg--presence-changed)
        (borg-presence-mode -1)
        (should (equal (car sent) '("presence" "--none")))
        (should-not borg--presence-timer)
        (should-not (memq #'borg--presence-changed window-selection-change-functions))))))

(ert-deftest borg-test-presence-reports-go-in-order ()
  "A report made while another runs waits for it, and only the last counts."
  (borg-test--with-presence
    (let (sentinels (running t))
      (cl-letf (((symbol-function 'make-process)
                 (lambda (&rest args)
                   (push (cdr (plist-get args :command)) sent)
                   (push (plist-get args :sentinel) sentinels)
                   'running))
                ((symbol-function 'process-live-p)
                 (lambda (process) (and (eq process 'running) running))))
        (borg--presence-send "block:1")
        (borg--presence-send nil)
        (borg--presence-send "block:2")
        (should (equal sent '(("presence" "block:1"))))
        ;; The first report ends: the latest one follows, the one between
        ;; them does not.
        (setq running nil)
        (funcall (car sentinels) 'running "finished\n")
        (should (equal sent '(("presence" "block:2") ("presence" "block:1"))))
        (funcall (car sentinels) 'running "finished\n")
        (should (= (length sent) 2))))))

(ert-deftest borg-test-presence-needs-the-program ()
  (borg-test--with-presence
    (cl-letf (((symbol-function 'executable-find) #'ignore))
      (should-error (borg-presence-mode 1) :type 'user-error)
      (should-not borg-presence-mode)
      (should-not sent))))

(provide 'borg-test)
;;; borg-test.el ends here
