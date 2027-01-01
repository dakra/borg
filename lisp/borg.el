;;; borg.el --- The Queen's side of borg  -*- lexical-binding: t; -*-

;; Version: 0.1.0
;; Package-Requires: ((emacs "29.1") (magit-section "4.3.7") (transient "0.7") (alert "1.2"))
;; Keywords: tools, processes

;;; Commentary:

;; borg runs coding-agent sessions as drones in Rex terminals and passes
;; mail between them.  This is the side of the person who runs it.
;;
;; `borg-inbox' shows what waits for you in all your cubes: questions,
;; drones that wait for your words, lasting steps to approve with exactly
;; what they would do, and the results of your directives.
;; `borg-overview' shows the directives with their drones, and the areas.
;; From both you jump to a drone's terminal, see what happened in a
;; directive with `borg-record', and close a directive, and `borg-new'
;; starts a directive.
;; `borg-area-add' starts a drone that proposes an area for a directory.
;; `borg-config' visits a cube's settings, and says what a directive would
;; start with each time you save them.
;;
;; `borg-mode' keeps these buffers current, shows in the mode line how
;; many items wait for you, and notifies you when a directive is parked on
;; you.  The two commands above turn it on.
;;
;; `borg-presence-mode' tells borg which drone's terminal you are in, so
;; that it types nothing there: the mail waits until you prompt that drone
;; yourself, or leave its terminal.
;;
;; All of it needs the `borg' program on your `exec-path'.  Emacs starts
;; it and goes on; what it answers is shown when it arrives.  The
;; terminals are rexel's.

;;; Code:

(require 'cl-lib)
(require 'crm)
(require 'diff-mode)
(require 'iso8601)
(require 'magit-section)
(require 'transient)
(require 'treesit)
(require 'alert)
(require 'subr-x)
(eval-when-compile
  (require 'let-alist))

(declare-function rexel-block-id "ext:rexel" (&optional buffer))
(declare-function rexel-block-buffer "ext:rexel" (block-id))
(declare-function rexel--connect-directory "ext:rexel" (callback &optional running))
(declare-function rexel--connect "ext:rexel" (host callback))
(declare-function rexel--hosts "ext:rexel")
(declare-function rexel--with-session "ext:rexel" (conn sid callback))
(declare-function rexel--pop-to-block "ext:rexel" (conn bid &optional action))
(declare-function ghostel-ensure-module "ext:ghostel")
(declare-function magit-diff-arguments "ext:magit-diff" (&optional mode))
(declare-function magit-diff-range "ext:magit-diff" (rev-or-range &optional args files))
(declare-function magit-show-commit "ext:magit-diff" (rev &optional args files module))
(declare-function magit-status-setup-buffer "ext:magit-status" (&optional directory))
(declare-function project-root "project" (project))
(declare-function markdown-ts-mode "markdown-ts-mode" ())
(declare-function markdown-ts-view-mode "markdown-ts-mode" ())
(declare-function markdown-ts-add-final-newline "markdown-ts-mode" ())
(declare-function markdown-ts-appear-mode "ext:markdown-ts-appear" (&optional arg))
(declare-function markdown-ts-appear-table--render "ext:markdown-ts-appear-table" (&optional width))

(defvar markdown-ts-view-mode-pre-init-hook)
(defvar markdown-ts-appear-auto-start)
(defvar markdown-ts-appear-diagram-renderers)
(defvar markdown-ts-appear-enable-math-preview)
(defvar treesit-auto-install-grammar)
(defvar borg-mode)
(defvar borg-words-mode)

(defgroup borg nil
  "Work through several coding-agent sessions at once."
  :group 'tools
  :prefix "borg-")

(defcustom borg-program "borg"
  "The borg program."
  :type 'string)

(defcustom borg-notify t
  "Whether to notify you when a directive is parked on you.
That is when a question to you or a step to approve arrives in the
inbox, or a drone that waits for your words.
The notification is shown by `alert', in the category `borg'."
  :type 'boolean)

(defcustom borg-show-block-function #'borg-show-block
  "The function that shows a drone's terminal.
It is called with the IDs of the terminal's Rex session and block, and
with the name Rex has for their machine, nil for this one."
  :type 'function)

(defcustom borg-presence-idle 300
  "Seconds without input after which you count as away from every terminal."
  :type 'natnum)

(defface borg-item-bar
  '((t :inherit shadow))
  "Face of the bar in the fringe beside what the inbox item at point says.")

;;; Calling borg

(defun borg--call (args callback &optional input)
  "Start the borg program with ARGS and return.
When it has ended, call CALLBACK with two arguments: whether it
succeeded, and what it printed, which after a failure is its error.
INPUT is a string for its standard input."
  (let* ((default-directory (expand-file-name "~/"))
         (out (generate-new-buffer " *borg*" t))
         (err (generate-new-buffer " *borg-error*" t))
         (left 2)
         process
         (ended
          (lambda (which _event)
            (unless (process-live-p which)
              (when (zerop (cl-decf left))
                (let* ((ok (and (eq (process-status process) 'exit)
                                (zerop (process-exit-status process))))
                       (text (with-current-buffer (if ok out err)
                               (string-remove-prefix "borg: " (string-trim (buffer-string))))))
                  (kill-buffer out)
                  (kill-buffer err)
                  (funcall callback ok text))))))
         ;; The program's errors arrive on a pipe of their own, which may
         ;; close after the program has ended.
         (errors (make-pipe-process :name "borg-error" :buffer err
                                    :noquery t :sentinel ended)))
    (condition-case signal
        (setq process (make-process :name "borg" :buffer out :stderr errors
                                    :command (cons borg-program args)
                                    :connection-type 'pipe :noquery t
                                    :sentinel ended))
      (file-error
       (delete-process errors)
       (kill-buffer out)
       (kill-buffer err)
       (funcall callback nil (error-message-string signal))))
    (when process
      ;; A program that has ended takes no input.  Its sentinel says how
      ;; it ended.
      (ignore-errors
        (when input
          (process-send-string process input))
        (process-send-eof process)))))

(defun borg--call-json (args callback &optional input)
  "Start the borg program with ARGS, which make it print JSON, and return.
When it has ended, call CALLBACK with two arguments: whether it
succeeded, and what it printed as an alist, or its error as a string.
INPUT is a string for its standard input."
  (borg--call args
              (lambda (ok text)
                (let ((answer text))
                  (when ok
                    (condition-case nil
                        (setq answer (json-parse-string
                                      text :object-type 'alist :array-type 'list
                                      :null-object nil :false-object nil))
                      (json-error
                       (setq ok nil answer "borg printed something else than JSON"))))
                  (funcall callback ok answer)))
              input))

;;; Cubes

(cl-defstruct (borg--cube (:constructor borg--cube-create) (:copier nil))
  "What is known of one cube."
  name
  default                       ; non-nil for the cube borg takes when none is named
  dir                           ; where its directives start that name no place
  start                         ; what its directives run on that name nothing
  workflows                     ; the names of the workflows there are
  directives                    ; as `borg ls' lists them, closed ones too
  areas
  items                         ; what waits in its inbox
  drafts                        ; by item: what it would do, see `borg--draft'
  error                         ; why borg did not answer
  loaded                        ; non-nil once its inbox was read
  (reading 0)                   ; how many answers of a reading are still out
  again                         ; non-nil when one more reading is due after it
  watch                         ; the process that follows its events
  timer                         ; set while a reading is due
  retry)                        ; set while a new watch is due

(defvar borg--cubes nil
  "The cubes, as `borg--cube' objects in the order borg lists them.")

(defvar borg--cubes-read nil
  "Non-nil once borg has listed the cubes.")

(defconst borg--watch-retry 15
  "Seconds after which a cube whose events stopped is followed again.")

(defun borg--read-all ()
  "Read the cubes again, and what each of them holds."
  (borg--call-json
   '("cube" "ls" "--json")
   (lambda (ok answer)
     (if (not ok)
         (message "borg: %s" answer)
       (let ((names (mapcar (lambda (cube) (alist-get 'name cube))
                            (alist-get 'cubes answer))))
         (dolist (cube borg--cubes)
           (unless (member (borg--cube-name cube) names)
             (borg--forget cube)))
         (setq borg--cubes
               (mapcar (lambda (listed)
                         (let* ((name (alist-get 'name listed))
                                (cube (or (seq-find (lambda (cube)
                                                      (equal (borg--cube-name cube) name))
                                                    borg--cubes)
                                          (borg--cube-create :name name))))
                           (setf (borg--cube-default cube) (alist-get 'default listed))
                           cube))
                       (alist-get 'cubes answer))
               borg--cubes-read t)
         (when borg-mode
           (dolist (cube borg--cubes)
             (borg--follow cube)
             (borg--read cube)))
         (borg--changed))))))

(defun borg--read (cube)
  "Read CUBE's directives and its inbox again.
While a reading is under way, one more follows it."
  (if (> (borg--cube-reading cube) 0)
      (setf (borg--cube-again cube) t)
    (let* ((name (borg--cube-name cube))
           listing items errors
           (done (lambda ()
                   (when (zerop (cl-decf (borg--cube-reading cube)))
                     (when listing
                       (setf (borg--cube-directives cube) (alist-get 'directives (car listing))
                             (borg--cube-areas cube) (alist-get 'areas (car listing))
                             (borg--cube-dir cube) (alist-get 'dir (car listing))
                             (borg--cube-start cube) (alist-get 'start (car listing))
                             (borg--cube-workflows cube) (alist-get 'workflows (car listing))))
                     (when items
                       (borg--take-items cube (alist-get 'items (car items))))
                     (setf (borg--cube-error cube) (car errors))
                     (borg--changed)
                     (when (borg--cube-again cube)
                       (setf (borg--cube-again cube) nil)
                       (when (memq cube borg--cubes)
                         (borg--read cube)))))))
      (setf (borg--cube-reading cube) 2)
      (borg--call-json (list "ls" "--cube" name "--json")
                       (lambda (ok answer)
                         (if ok
                             (setq listing (list answer))
                           (push answer errors))
                         (funcall done)))
      (borg--call-json (list "inbox" "--cube" name "--json")
                       (lambda (ok answer)
                         (if ok
                             (setq items (list answer))
                           (push answer errors))
                         (funcall done))))))

(defconst borg--parking-kinds '("question" "approval" "turn" "plan")
  "The kinds of inbox item that park their directive on you.")

(defun borg--take-items (cube items)
  "Take ITEMS as what waits in CUBE's inbox.
Notify of each new one that parks its directive."
  (let ((known (mapcar (lambda (item) (alist-get 'id item)) (borg--cube-items cube))))
    (when (and borg-notify (borg--cube-loaded cube))
      (dolist (item items)
        (let-alist item
          (when (and (member .kind borg--parking-kinds)
                     (not (member .id known)))
            (alert (format "%s: %s" .kind .title)
                   :title (format "borg: %s waits for you" .directive)
                   :category 'borg))))))
  (setf (borg--cube-drafts cube)
        (seq-filter (lambda (draft)
                      (seq-some (lambda (item) (eql (alist-get 'id item) (car draft)))
                                items))
                    (borg--cube-drafts cube))
        (borg--cube-items cube) items
        (borg--cube-loaded cube) t))

(defun borg--read-soon (cube)
  "Read CUBE again in a moment, once for all that happens until then."
  (unless (borg--cube-timer cube)
    (setf (borg--cube-timer cube)
          (run-with-timer 0.2 nil
                          (lambda ()
                            (setf (borg--cube-timer cube) nil)
                            (borg--read cube))))))

(defun borg--follow (cube)
  "Follow CUBE's events, so that each one leads to reading it again.
What was read of its drafts is dropped: one may have changed while no
events were followed."
  (unless (process-live-p (borg--cube-watch cube))
    (let ((default-directory (expand-file-name "~/")))
      (setf (borg--cube-drafts cube) nil
            (borg--cube-watch cube)
            (make-process
             :name "borg-watch"
             :command (list borg-program "watch" "--cube" (borg--cube-name cube) "--json")
             :connection-type 'pipe
             :noquery t
             :filter (lambda (process output) (borg--watched cube process output))
             :sentinel (lambda (process _event)
                         (unless (process-live-p process)
                           (borg--watch-ended cube process))))))))

(defun borg--watched (cube process output)
  "Handle OUTPUT of PROCESS, which prints CUBE's events one to a line."
  (let* ((text (concat (process-get process 'rest) output))
         (lines (split-string text "\n")))
    (process-put process 'rest (car (last lines)))
    (dolist (line (butlast lines))
      (when-let* ((event (ignore-errors
                           (json-parse-string line :object-type 'alist))))
        (let-alist event
          ;; What an approval would do has changed.
          (when (equal .kind "inbox.changed")
            (borg--drop-draft cube (string-to-number (or .detail "")))))
        (borg--read-soon cube)))))

(defun borg--watch-ended (cube process)
  "Follow CUBE again in a while, after PROCESS that followed it has ended."
  (when (and borg-mode
             (eq process (borg--cube-watch cube))
             (memq cube borg--cubes)
             (not (borg--cube-retry cube)))
    (setf (borg--cube-retry cube)
          (run-with-timer borg--watch-retry nil
                          (lambda ()
                            (setf (borg--cube-retry cube) nil)
                            (when (and borg-mode (memq cube borg--cubes))
                              (borg--follow cube)
                              (borg--read cube)))))))

(defun borg--forget (cube)
  "Stop following CUBE."
  (dolist (timer (list (borg--cube-timer cube) (borg--cube-retry cube)))
    (when timer
      (cancel-timer timer)))
  (setf (borg--cube-timer cube) nil
        (borg--cube-retry cube) nil)
  (when-let* ((watch (borg--cube-watch cube)))
    (setf (borg--cube-watch cube) nil)
    (delete-process watch)))

(defun borg--draft (cube id)
  "Return what is read of what the approval ID of CUBE would do.
That is nil, or a list: (draft TEXT SEAL ITEM) with the draft, what borg
takes for a proof that it was looked at, and the item as borg shows it in
full, (failed WHY), or (reading) while borg is asked."
  (alist-get id (borg--cube-drafts cube)))

(defun borg--drop-draft (cube id)
  "Forget what is read of what the approval ID of CUBE would do."
  (setf (alist-get id (borg--cube-drafts cube) nil 'remove) nil))

(defun borg--waiting ()
  "Return how many items wait for you, in all cubes."
  (apply #'+ (mapcar (lambda (cube) (length (borg--cube-items cube))) borg--cubes)))

(defun borg--directive (cube id)
  "Return the directive ID of CUBE as borg lists it, or nil."
  (seq-find (lambda (directive) (equal (alist-get 'id directive) id))
            (borg--cube-directives cube)))

(defun borg--parked-p (cube id)
  "Return non-nil if the directive ID of CUBE is parked on you."
  (seq-some (lambda (item)
              (and (equal (alist-get 'directive item) id)
                   (member (alist-get 'kind item) borg--parking-kinds)))
            (borg--cube-items cube)))

;;; The mode line

(defvar borg-changed-hook nil
  "Hook run when what is known of the cubes has changed.
`borg-directives', `borg-items' and `borg-errors' return it.")

(defvar borg-mode-line ""
  "What `borg-mode' shows in the mode line.")
(put 'borg-mode-line 'risky-local-variable t)

(defvar-keymap borg--mode-line-map
  "<mode-line> <mouse-1>" #'borg-inbox)

(defun borg--changed ()
  "Show what is known of the cubes now, in the mode line and the buffers."
  (let ((count (borg--waiting)))
    (setq borg-mode-line
          (if (or (zerop count) (not borg-mode))
              ""
            (propertize (format " borg:%d" count)
                        'help-echo "Items that wait for you in borg's inbox"
                        'mouse-face 'mode-line-highlight
                        'local-map borg--mode-line-map))))
  (force-mode-line-update t)
  (dolist (name '("*borg-inbox*" "*borg*"))
    (when-let* ((buffer (get-buffer name)))
      (borg--render buffer)))
  ;; A record is read again where it is seen.
  (dolist (buffer (buffer-list))
    (when (and (eq (buffer-local-value 'major-mode buffer) 'borg-record-mode)
               (get-buffer-window buffer t))
      (borg--read-record buffer)))
  (run-hooks 'borg-changed-hook))

;;;###autoload
(define-minor-mode borg-mode
  "Keep up with what happens in your cubes.
Show in the mode line how many items wait for you in the inbox, notify
you when a directive is parked on you, see `borg-notify', and keep the
buffers of `borg-inbox', `borg-overview' and `borg-record' current.  For
this, one borg process per cube follows the cube's events, which starts
the cube's vinculum when it does not run, also one that was stopped."
  :global t
  :group 'borg
  (cond
   (borg-mode
    (unless (executable-find borg-program)
      (setq borg-mode nil)
      (user-error "The program `%s' is not on `exec-path'" borg-program))
    ;; A list that begins with a symbol would be a conditional.
    (unless global-mode-string
      (setq global-mode-string (list "")))
    (add-to-list 'global-mode-string 'borg-mode-line t)
    (borg--read-all))
   (t
    (mapc #'borg--forget borg--cubes)
    (setq global-mode-string (delq 'borg-mode-line global-mode-string))
    (borg--changed))))

;;; Sections

(defclass borg-cube-section (magit-section) ())
(defclass borg-directive-section (magit-section) ())
;; Only that an item has a face for its heading counts: with it, the
;; sections that hold an item leave its highlight to the method for items.
(defclass borg-item-section (magit-section)
  ((heading-highlight-face :initform 'magit-section-highlight)))
(defclass borg-drone-section (magit-section) ())
;; What the draft of a step to approve holds.
(defclass borg-draft-section (magit-section) () :abstract t)
(defclass borg-commit-section (borg-draft-section) ())
(defclass borg-file-section (borg-draft-section) ())
(defclass borg-hunk-section (borg-draft-section) ())

;; The value of a cube's section is the cube.  A directive, an item and a
;; drone have a pair of their cube and what borg printed of them.  The value
;; of a commit is its hash, that of a file its name, and that of a hunk the
;; line of its ranges.

(cl-defmethod magit-section-ident-value ((section borg-cube-section))
  "Return the name of the cube of SECTION."
  (borg--cube-name (oref section value)))

(cl-defmethod magit-section-ident-value ((section borg-directive-section))
  "Return the ID of the directive of SECTION."
  (alist-get 'id (cdr (oref section value))))

(cl-defmethod magit-section-ident-value ((section borg-item-section))
  "Return the ID of the inbox item of SECTION."
  (alist-get 'id (cdr (oref section value))))

(cl-defmethod magit-section-ident-value ((section borg-drone-section))
  "Return the designation of the drone of SECTION."
  (alist-get 'designation (cdr (oref section value))))

(define-fringe-bitmap 'borg-item-bar [#b00110000] nil nil '(top t))

(cl-defmethod magit-section-highlight ((section borg-item-section))
  "Highlight the heading of SECTION, and put a bar in the fringe beside its body.
What the item says keeps its own faces."
  (with-slots (start content end) section
    (magit-section-highlight-range start (or content end)))
  (borg--show-bar section))

(cl-defmethod magit-section-highlight ((section borg-draft-section))
  "Highlight the first line of SECTION, and show the bar of its item.
The lines of a diff keep their own faces."
  (with-slots (start content end) section
    (magit-section-highlight-range start (or content end)))
  (when-let* ((item (borg--section-at 'borg-item-section section)))
    (borg--show-bar item)))

(defun borg--show-bar (section)
  "Put a bar in the fringe beside what SECTION, an inbox item, says."
  (with-slots (content end) section
    (when content
      ;; While the body is hidden, the line after the heading starts at
      ;; the body's first character, and shows no bar.  The zero width
      ;; keeps the prefix from being drawn as a space then.
      (let ((bar (propertize " " 'display
                             `((when (not (oref ,section hidden))
                                 left-fringe borg-item-bar borg-item-bar)
                               (space :width 0))))
            (pos (marker-position content)))
        ;; The `wrap-prefix' of an overlay hides that of the text, so each
        ;; run of the same one has an overlay that repeats it.
        (while (< pos end)
          (let* ((next (next-single-property-change pos 'wrap-prefix nil end))
                 (overlay (make-overlay pos next nil t)))
            (overlay-put overlay 'line-prefix bar)
            (overlay-put overlay 'wrap-prefix
                         (concat bar (get-text-property pos 'wrap-prefix)))
            (overlay-put overlay 'evaporate t)
            (push overlay magit-section-highlight-overlays)
            (setq pos next)))))))

(defun borg--section-at (class &optional section)
  "Return the section of CLASS that point is in, or that holds SECTION, or nil."
  (let ((section (or section (magit-current-section))))
    (while (and section (not (cl-typep section class)))
      (setq section (oref section parent)))
    section))

(defun borg--at (class)
  "Return the value of the section of CLASS that point is in, or nil."
  (and-let* ((section (borg--section-at class)))
    (oref section value)))

(defvar-local borg--insert nil
  "The function that inserts the content of this buffer.")

(defun borg--place ()
  "Return where point is: its section, the line in it, the column, the line.
Return nil in a buffer without sections."
  (when-let* ((section (magit-current-section)))
    (list (magit-section-ident section)
          (count-lines (oref section start) (pos-bol))
          (current-column)
          (line-number-at-pos))))

(defun borg--goto (place)
  "Move point to PLACE, as `borg--place' returned it before the buffer changed.
Without its section, go to the heading of the inbox item it was in, and
without that, stay on the line."
  (pcase-let* ((`(,ident ,line ,column ,number) place)
               (section (and ident (magit-get-section ident)))
               (item (cl-member 'borg-item-section ident :key #'car)))
    (cond (section
           (goto-char (oref section start))
           (forward-line line)
           (move-to-column column)
           ;; Past the lines the section has now, stay at its end, so that
           ;; a region that ends here touches the same items.
           (unless (magit-section-equal section (magit-current-section))
             (goto-char (1- (oref section end)))))
          ((setq section (and item (magit-get-section item)))
           ;; At the end of the line, so that a region that ends here still
           ;; touches the item.
           (goto-char (1- (oref section content))))
          (t
           (goto-char (point-min))
           (forward-line (1- (or number 1)))))))

(defun borg--render (buffer)
  "Insert the content of BUFFER again.
Keep point where it is, in the buffer and in each window that shows it,
keep the mark, and keep what each window shows above its point.
A region that would touch a step to approve that it did not touch before
is no longer active."
  (with-current-buffer buffer
    (when borg--insert
      (let* ((inhibit-read-only t)
             (windows (get-buffer-window-list buffer nil t))
             (places (mapcar (lambda (window)
                               (save-excursion
                                 (goto-char (window-point window))
                                 (cons (borg--place)
                                       (count-lines (window-start window) (pos-bol)))))
                             windows))
             (place (borg--place))
             (mark (and (mark t)
                        (save-excursion (goto-char (mark t)) (borg--place))))
             (steps (lambda ()
                      (and (use-region-p)
                           (mapcar #'magit-section-ident (borg--approvals-in-region)))))
             (selected (funcall steps)))
        (erase-buffer)
        (funcall borg--insert)
        ;; Sections that were closed are closed again.
        (let ((magit-section-cache-visibility nil))
          (magit-section-show magit-root-section))
        (when mark
          (borg--goto mark)
          (set-marker (mark-marker) (point)))
        (borg--goto place)
        (when (seq-difference (funcall steps) selected)
          (deactivate-mark))
        (cl-mapc (lambda (window place)
                   (save-excursion
                     (borg--goto (car place))
                     (set-window-point window (point))
                     (forward-line (- (cdr place)))
                     (set-window-start window (point) t)))
                 windows places)
        (magit-section-update-highlight t)))))

(defun borg--insert-text (text &optional face)
  "Insert TEXT as lines of a section's body, in FACE."
  (let ((start (point)))
    (insert (replace-regexp-in-string
             "^.*\n\\|^.+"
             (lambda (line)
               (let ((border (get-text-property 0 'line-prefix line))
                     ;; In a quote, the first line of code has it only
                     ;; after the mark of the quote.
                     (wrap (get-text-property (1- (length line)) 'wrap-prefix line)))
                 (propertize
                  (concat (cond
                           ;; The border of a code block is beside its blank
                           ;; lines too.
                           (border (propertize "      " 'display (concat "      " border)))
                           ((equal line "\n") nil)
                           ((text-property-any 0 (length line) 'invisible nil line)
                            "      ")
                           ;; A line that is hidden as a whole is hidden with
                           ;; its indentation.
                           (t (propertize "      " 'invisible
                                          (get-text-property 0 'invisible line))))
                          line)
                  ;; The same string for each line without a border, which
                  ;; `borg--show-bar' then covers with one overlay.
                  'wrap-prefix (if wrap (concat "      " wrap) "      "))))
             text t t))
    (unless (bolp)
      (insert (propertize "\n" 'wrap-prefix
                          (get-text-property (1- (point)) 'wrap-prefix))))
    (when face
      (put-text-property start (point) 'font-lock-face face))))

(defun borg--ago (time)
  "Return how long ago TIME was, in short.  TIME is as borg prints it."
  (let ((seconds (float-time (time-subtract nil (encode-time (iso8601-parse time))))))
    (cond ((< seconds 60) "now")
          ((< seconds 3600) (format "%dm" (/ seconds 60)))
          ((< seconds 86400) (format "%dh" (/ seconds 3600)))
          (t (format "%dd" (/ seconds 86400))))))

(defun borg--shadow (&rest strings)
  "Return STRINGS as one, in a face that stands back."
  (propertize (apply #'concat strings) 'font-lock-face 'shadow))

(defun borg--insert-unread ()
  "Insert what a buffer shows while nothing is known of the cubes."
  (insert (cond ((not borg--cubes-read) "Reading the cubes…")
                ((not borg--cubes)
                 "There is no cube yet.  `borg setup' in a shell makes one."))
          "\n"))

(defvar-keymap borg-section-mode-map
  :parent magit-section-mode-map
  "RET" #'borg-visit
  "c" #'borg-new
  "i" #'borg-inbox
  "k" #'borg-close
  "l" #'borg-record
  "o" #'borg-overview)

(define-derived-mode borg-section-mode magit-section-mode "Borg"
  "Parent mode of the buffers that show what borg knows."
  :interactive nil
  (setq truncate-lines nil
        word-wrap t)
  (setq-local revert-buffer-function (lambda (&rest _) (borg-refresh))))

(defun borg--show (name mode)
  "Show the buffer NAME, which is in MODE."
  (let ((buffer (get-buffer-create name)))
    (with-current-buffer buffer
      (unless (derived-mode-p mode)
        (funcall mode)))
    (if borg-mode
        (borg--read-all)
      (borg-mode 1))
    (borg--render buffer)
    (pop-to-buffer-same-window buffer)))

(defun borg-refresh ()
  "Read everything in the borg buffers again."
  (interactive)
  (dolist (cube borg--cubes)
    (setf (borg--cube-drafts cube) nil))
  (borg--read-all))

;;; The inbox

(defvar-keymap borg-inbox-mode-map
  :parent borg-section-mode-map
  "a" #'borg-accept
  "A" #'borg-accept-all
  "r" #'borg-refuse
  "w" #'borg-answer
  "d" #'borg-show-draft)

(define-derived-mode borg-inbox-mode borg-section-mode "Borg-Inbox"
  "Mode of the buffer that shows what waits for you in your cubes.
An item opens to what it asks, and for a step to approve to exactly what
the step would do.  The files of a diff open to their changes.  On a
commit or a file of a step, \\<borg-inbox-mode-map>\\[borg-visit] shows it in magit.

\\{borg-inbox-mode-map}"
  :interactive nil
  (setq borg--insert #'borg--insert-inbox)
  (setq header-line-format
        (substitute-command-keys
         (concat " \\<borg-inbox-mode-map>\\[borg-accept] accept"
                 "  \\[borg-accept-all] accept all  \\[borg-refuse] refuse"
                 "  \\[borg-answer] answer in words  \\[borg-show-draft] diff"
                 "  \\[borg-visit] terminal  \\[borg-record] record  \\[borg-close] close"
                 "  \\[borg-new] new directive  \\[borg-overview] overview"))))

;;;###autoload
(defun borg-inbox ()
  "Show what waits for you in your cubes."
  (interactive)
  (borg--show "*borg-inbox*" #'borg-inbox-mode))

(defun borg--insert-inbox ()
  "Insert the inbox of every cube."
  (magit-insert-section (magit-section)
    ;; A region that starts in the text of the root section is an error in
    ;; `magit-region-sections'.
    (magit-insert-section (magit-section 'count)
      (let ((count (borg--waiting)))
        (cond ((not borg--cubes) (borg--insert-unread))
              ((zerop count) (insert "Nothing waits for you.\n"))
              (t (insert (format "%d %s for you.\n" count (if (= count 1) "item waits" "items wait"))))))
      (insert "\n"))
    (dolist (cube borg--cubes)
      (when (or (borg--cube-items cube) (borg--cube-error cube))
        (magit-insert-section (borg-cube-section cube)
          (magit-insert-heading (borg--cube-name cube))
          (when-let* ((error (borg--cube-error cube)))
            (borg--insert-text error 'error))
          (dolist (group (borg--by-directive (borg--cube-items cube)))
            (let ((directive (or (borg--directive cube (car group))
                                 `((id . ,(car group))))))
              (magit-insert-section (borg-directive-section (cons cube directive))
                (magit-insert-heading
                  (concat "  " (propertize (car group) 'font-lock-face 'magit-section-heading)
                          (and-let* ((area (alist-get 'area directive)))
                            (borg--shadow "  " area))))
                (dolist (item (cdr group))
                  (borg--insert-item cube item)))))
          (insert "\n"))))))

(defun borg--by-directive (items)
  "Return ITEMS as a list of (DIRECTIVE . ITEMS), in the order of ITEMS."
  (let (groups)
    (dolist (item items)
      (let ((id (alist-get 'directive item)))
        (if-let* ((group (assoc id groups)))
            (push item (cdr group))
          (push (list id item) groups))))
    (mapcar (lambda (group) (cons (car group) (nreverse (cdr group))))
            (nreverse groups))))

(defun borg--insert-item (cube item)
  "Insert ITEM of CUBE's inbox, closed until it is opened."
  (magit-insert-section (borg-item-section (cons cube item) t)
    (let-alist item
      (magit-insert-heading
        (concat "    " (borg--shadow (format "%d " .id))
                (borg--item-kind .kind)
                "  " .title
                (borg--shadow "  " (or .drone "") "  " (borg--ago .created))))
      (magit-insert-section-body
        (borg-insert-item-body cube item)))))

(defun borg--item-kind (kind)
  "Return KIND, the kind of an inbox item, in the face of its kind."
  (propertize kind 'font-lock-face
              (pcase kind
                ((or "approval" "plan") 'warning)
                ((or "question" "turn") 'font-lock-keyword-face)
                ("result" 'success)
                (_ 'error))))

(defun borg-insert-item-body (cube item)
  "Insert what ITEM of CUBE's inbox says, and for an approval its draft.
Call it while a section is inserted.  A draft holds sections of its own,
which use the keymap of that section."
  (let-alist item
    (when-let* ((waits (borg--waits cube item)))
      (borg--insert-text waits 'shadow))
    (when (and .body (not (string-empty-p .body)))
      (borg--insert-text (concat "\n" (borg--fontify-markdown .body))))
    (when (equal .kind "approval")
      (pcase (borg--draft cube .id)
        (`(draft ,text ,_ ,full)
         (if (alist-get 'repo full)
             (borg--insert-changes text)
           (borg--insert-text (concat "\n" text))))
        (`(failed ,why) (borg--insert-text (concat "\n" why) 'error))
        (draft (unless draft
                 (borg--read-draft cube .id))
               (borg--insert-text "\nReading what it would do…" 'shadow))))
    (insert "\n")))

(defun borg--waits (cube item)
  "Return a line that says what depends on the answer to ITEM of CUBE."
  (let-alist item
    (let ((parent (alist-get 'parent (borg--directive cube .directive)))
          (under (seq-count (lambda (directive)
                              (and (equal (alist-get 'parent directive) .directive)
                                   (not (equal (alist-get 'state directive) "closed"))))
                            (borg--cube-directives cube))))
      (pcase .kind
        ((or "question" "approval" "turn" "plan")
         (concat .directive " is parked on this"
                 (and parent (concat ", and " parent " waits for it"))
                 "."))
        ("result"
         (concat "Accepting it closes " .directive
                 (and (> under 0) (format " and the %d requested under it" under))
                 "."))))))

(defun borg--read-draft (cube id &optional then)
  "Read what the approval ID of CUBE would do, and call THEN with it.
THEN takes it as `borg--draft' returns it."
  (let ((reading (list 'reading)))
    (setf (alist-get id (borg--cube-drafts cube)) reading)
    (borg--call-json
     (list "inbox" (number-to-string id) "--cube" (borg--cube-name cube) "--json")
     (lambda (ok answer)
       ;; What it would do may have changed since borg was asked.
       (when (eq (borg--draft cube id) reading)
         (let* ((item (and ok (car (alist-get 'items answer))))
                (text (alist-get 'draft item)))
           (setf (alist-get id (borg--cube-drafts cube))
                 (cond ((not ok) (list 'failed answer))
                       ((member text '(nil ""))
                        (list 'failed "borg did not say what this would do"))
                       (t (list 'draft text (alist-get 'seal item) item))))
           (borg--changed)
           (when (and then ok (not (member text '(nil ""))))
             (funcall then (borg--draft cube id)))))))))

(defun borg--markdown-p (mode)
  "Return non-nil where Emacs has MODE and the grammars of Markdown."
  (and (fboundp mode)
       (treesit-ready-p '(markdown markdown-inline) t)))

(defun borg--fontify-markdown (text)
  "Return TEXT, which is Markdown, as `markdown-ts-view-mode' shows it.
Where Emacs has `markdown-ts-appear-mode', that draws its tables, quotes
and code blocks, and a table fits the window of the current buffer.
Code blocks are in the colours of their languages.  Where the mode of
one of those languages fails, no code block is.  Return TEXT as it is
where Emacs lacks the mode or its grammars, and where the mode fails."
  (or (and (borg--markdown-p 'markdown-ts-view-mode)
           ;; `borg--insert-text' indents it by six columns.
           (let ((width (- (window-max-chars-per-line (get-buffer-window nil t)) 6)))
             (or (ignore-errors (borg--markdown text t width))
                 (with-demoted-errors "borg: Markdown is shown as written: %S"
                   (borg--markdown text nil width)))))
      text))

(defun borg--markdown (text natively width)
  "Return TEXT as `borg--fontify-markdown' does, or signal an error.
With NATIVELY, a code block is in the colours of its language.  A table
that `markdown-ts-appear-mode' draws is at most WIDTH columns wide."
  (with-temp-buffer
    (insert text)
    (let ((markdown-ts-view-mode-pre-init-hook
           (list #'markdown-ts-add-final-newline
                 (lambda ()
                   (setq-local markdown-ts-fontify-code-blocks-natively natively))))
          ;; A code block in a language without its grammar asks for none.
          (treesit-auto-install-grammar nil))
      (delay-mode-hooks (markdown-ts-view-mode))
      ;; No image is read or fetched for what a drone wrote.
      (setq-local markdown-ts-inline-images nil)
      (when (fboundp 'markdown-ts-appear-mode)
        (with-demoted-errors "borg: Tables are shown as written: %S"
          (borg--markdown-appear width)))
      (font-lock-ensure))
    ;; Each row of a table is drawn by an overlay.  The last comes first: a
    ;; row inserted before another would be in the overlay of that one.
    (let ((inhibit-read-only t)
          (inhibit-modification-hooks t))
      (dolist (overlay (sort (overlays-in (point-min) (point-max))
                             (lambda (a b) (> (overlay-start a) (overlay-start b)))))
        (when-let* ((row (overlay-get overlay 'display))
                    ((stringp row)))
          (goto-char (overlay-start overlay))
          (delete-region (point) (overlay-end overlay))
          (insert row))))
    (let* ((string (buffer-string))
           (end (length string))
           (pos 0))
      ;; A code block has its background from an overlay.
      (dolist (overlay (overlays-in (point-min) (point-max)))
        (when-let* ((face (overlay-get overlay 'face)))
          (font-lock-append-text-property
           (1- (overlay-start overlay)) (1- (overlay-end overlay))
           'face face string)))
      ;; Font lock removes `face' in a buffer of sections.
      (while (< pos end)
        (let ((next (next-single-property-change pos 'face string end)))
          (when-let* ((face (get-text-property pos 'face string)))
            (put-text-property pos next 'font-lock-face face string))
          (setq pos next)))
      (remove-list-of-text-properties 0 end '(face) string)
      string)))

(defun borg--markdown-appear (width)
  "Turn on `markdown-ts-appear-mode', with tables at most WIDTH columns wide.
No markup is revealed, and no program draws a diagram or a formula."
  ;; Loaded first, so that what an init file sets then is not set in the
  ;; bindings below.
  (require 'markdown-ts-appear)
  (let ((markdown-ts-appear-auto-start nil)
        (markdown-ts-appear-diagram-renderers nil)
        (markdown-ts-appear-enable-math-preview nil))
    (markdown-ts-appear-mode)
    (markdown-ts-appear-table--render width)))

(defconst borg--small-diff 100
  "The most lines of a diff whose files are open from the start.")

(defun borg--insert-changes (draft)
  "Insert DRAFT, what a step to approve would do in a git repository.
Each of its commits is a section, and so is each file of its diff."
  (pcase-let ((`(,words . ,files) (borg--split-before "^diff --git " draft)))
    (if (not (string-match "^Its commits.*:\n\n\\(\\(?:    .*\n\\)+\\)" words))
        (borg--insert-text (concat "\n" words))
      (let ((commits (match-string 1 words))
            (rest (substring words (match-end 1))))
        (borg--insert-text (concat "\n" (substring words 0 (match-beginning 1))))
        (dolist (commit (split-string commits "\n" t))
          (magit-insert-section section (borg-commit-section (car (split-string commit)))
            (borg--take-keymap section)
            (borg--insert-text commit)))
        (borg--insert-text rest)))
    (when files
      (borg--insert-files files))))

(defun borg--take-keymap (section)
  "Give SECTION the keymap of the section that holds it."
  (oset section keymap (oref (oref section parent) keymap)))

(defun borg--split-before (regexp text)
  "Return the parts of TEXT, split before each match of REGEXP.
The first is what comes before all of them, and may be empty."
  (let ((start 0) (from 0) parts)
    (while (string-match regexp text from)
      (push (substring text start (match-beginning 0)) parts)
      (setq start (match-beginning 0)
            from (match-end 0)))
    (nreverse (cons (substring text start) parts))))

(defun borg--insert-files (files)
  "Insert FILES, the parts of a diff that are about one file each.
They are closed, unless the diff is small."
  (let ((closed (> (apply #'+ (mapcar (lambda (file) (cl-count ?\n file)) files))
                   borg--small-diff))
        (files (mapcar (lambda (file) (borg--split-before "^@@ " file)) files)))
    (borg--insert-text (concat (if (cdr files) (format "%d files" (length files)) "1 file")
                               (borg--count-changes (mapcan (lambda (file)
                                                              (copy-sequence (cdr file)))
                                                            files))))
    (pcase-dolist (`(,header . ,hunks) files)
      (magit-insert-section section (borg-file-section (borg--diff-path header) closed)
        (borg--take-keymap section)
        (borg--insert-text (concat (propertize (borg--diff-heading header)
                                               'font-lock-face 'bold)
                                   (borg--count-changes hunks)))
        (magit-insert-heading)
        (magit-insert-section-body
          ;; The heading says what these lines do.
          (borg--insert-text (replace-regexp-in-string
                              "^\\(?:diff --git\\|index\\|---\\|\\+\\+\\+\\) .*\n?" "" header)
                             'shadow)
          (mapc #'borg--insert-hunk hunks))))))

(defun borg--insert-hunk (hunk)
  "Insert HUNK, a part of a diff that starts with the line of its ranges."
  (let ((heading (substring hunk 0 (string-match "\n" hunk))))
    (magit-insert-section section (borg-hunk-section heading)
      (borg--take-keymap section)
      (borg--insert-text (propertize heading 'font-lock-face 'diff-hunk-header))
      (magit-insert-heading)
      (borg--insert-text
       (replace-regexp-in-string
        "^[-+].*"
        (lambda (line)
          (propertize line 'font-lock-face
                      (if (eq (aref line 0) ?+) 'diff-added 'diff-removed)))
        (substring hunk (min (length hunk) (1+ (length heading)))) t t)))))

(defun borg--count-changes (hunks)
  "Return how many lines HUNKS add and remove, as \"  +3 -1\"."
  (let ((added 0) (removed 0))
    (dolist (hunk hunks)
      (dolist (line (split-string hunk "\n" t))
        (pcase (aref line 0)
          (?+ (cl-incf added))
          (?- (cl-incf removed)))))
    (concat (and (< 0 (+ added removed)) " ")
            (and (< 0 added)
                 (concat " " (propertize (format "+%d" added)
                                         'font-lock-face 'diff-indicator-added)))
            (and (< 0 removed)
                 (concat " " (propertize (format "-%d" removed)
                                         'font-lock-face 'diff-indicator-removed))))))

(defun borg--diff-heading (header)
  "Return a line for the file that HEADER, the start of its diff, is about.
It names the mode of the file where that changes, and that of a new file
unless it is the one of a plain file."
  (let ((path (borg--diff-path header)))
    (concat
     (cond ((string-match "^\\(rename\\|copy\\) from \\(.*\\)$" header)
            (format "%-10s %s -> %s"
                    (if (equal (match-string 1 header) "copy") "copied" "renamed")
                    (borg--unquote-path (match-string 2 header)) path))
           ((string-match-p "^new file mode " header) (format "%-10s %s" "new file" path))
           ((string-match-p "^deleted file mode " header) (format "%-10s %s" "deleted" path))
           (t (format "%-10s %s" "modified" path)))
     (cond ((string-match "^old mode \\(.*\\)\nnew mode \\(.*\\)$" header)
            (format "  mode %s -> %s" (match-string 1 header) (match-string 2 header)))
           ((and (string-match "^new file mode \\(.*\\)$" header)
                 (not (equal (match-string 1 header) "100644")))
            (format "  mode %s" (match-string 1 header)))))))

(defun borg--diff-path (header)
  "Return the name of the file that HEADER, the start of its diff, is about.
Of a file that was renamed, that is the new one."
  (cond ((string-match "^\\(?:rename\\|copy\\) to \\(.*\\)$" header)
         (borg--unquote-path (match-string 1 header)))
        ;; Both names are the same, and git quotes both or none.
        ((string-match "\\`diff --git \\(\"?\\)a/\\(.*\\)\\1 \\1b/\\2\\1$" header)
         (let ((quote (match-string 1 header)))
           (borg--unquote-path (concat quote (match-string 2 header) quote))))))

(defun borg--unquote-path (path)
  "Return PATH as the file is named, where git printed it in quotes."
  (if (string-prefix-p "\"" path)
      (decode-coding-string (read path) 'utf-8)
    path))

(defun borg--item-at-point ()
  "Return the inbox item at point as a pair of its cube and the item."
  (or (borg--at 'borg-item-section)
      (user-error "No inbox item here")))

(defun borg--some-words (words)
  "Return WORDS for a drone, and refuse none."
  (when (string-empty-p words)
    (user-error "Nothing was said"))
  words)

(defun borg--write-answer (cube item kind header does send)
  "Show the buffer to write words of KIND on ITEM of CUBE in.
HEADER, DOES and SEND are as for `borg--write-words'."
  (borg--write-words (format "*borg-%s: %s %d*"
                             kind (borg--cube-name cube) (alist-get 'id item))
                     header does send))

(defun borg--answer (cube item verdict words &optional seen done)
  "Answer ITEM of CUBE's inbox.
VERDICT is \"accept\", \"refuse\" or nil, and WORDS is what you say to the
drone, or nil.  SEEN is the seal of the draft that was looked at: borg
carries an accept out only while the item still shows that draft.
Call DONE, when given, with whether borg took the answer."
  (let ((id (alist-get 'id item)))
    (borg--call `("answer" ,(number-to-string id)
                  ,@(and verdict (list verdict))
                  ,@(and seen (list (concat "--seen=" seen)))
                  ;; Words go by standard input, where none of them is
                  ;; taken for a verdict.
                  ,@(and words '("-"))
                  "--cube" ,(borg--cube-name cube))
                (lambda (ok answer)
                  (unwind-protect
                      (progn
                        (message "borg: item %d: %s" id answer)
                        (borg--drop-draft cube id)
                        (borg--read cube))
                    (when done
                      (funcall done ok))))
                words)))

(defun borg--approvals-in (section)
  "Return the sections of the steps to approve in SECTION."
  (if (cl-typep section 'borg-item-section)
      (and (equal (alist-get 'kind (cdr (oref section value))) "approval")
           (list section))
    (mapcan #'borg--approvals-in (oref section children))))

(defun borg--approvals-in-region ()
  "Return the sections of the steps to approve that the region touches."
  (let ((end (region-end))
        sections)
    (save-excursion
      (goto-char (region-beginning))
      (while (< (point) end)
        (when-let* ((section (borg--section-at 'borg-item-section))
                    ((equal (alist-get 'kind (cdr (oref section value))) "approval"))
                    ((not (memq section sections))))
          (push section sections))
        (forward-line 1)))
    (nreverse sections)))

(defun borg--step-line (draft)
  "Return the line that names the step of DRAFT, a list of its cube and its item.
Name the cube where there are several."
  (let-alist (nth 1 draft)
    (format "  %s%d %s\n"
            (if (cdr borg--cubes) (concat (borg--cube-name (car draft)) " ") "")
            .id .title)))

(defun borg--accept-steps (sections)
  "Accept the steps to approve of SECTIONS.
Open those that do not show what they would do, and accept none.  When
all of them show it, accept them after one question."
  (let* ((drafts (mapcar (lambda (section)
                           (pcase-let ((`(,cube . ,item) (oref section value)))
                             (list cube item (borg--draft cube (alist-get 'id item))
                                   section)))
                         sections))
         (unseen (seq-filter (pcase-lambda (`(,_ ,_ ,draft ,section))
                               (or (magit-section-invisible-p section)
                                   (not (eq (car draft) 'draft))))
                             drafts)))
    (cond (unseen
           ;; A section that opens inserts its body where the next one
           ;; starts, which may be where point or the mark is.
           (let ((point (borg--place))
                 (mark (and (mark t)
                            (save-excursion (goto-char (mark t)) (borg--place)))))
             (pcase-dolist (`(,cube ,item ,draft ,section) unseen)
               (when (eq (car draft) 'failed)
                 (borg--drop-draft cube (alist-get 'id item)))
               (dolist (closed (magit-section-lineage section t))
                 (when (oref closed hidden)
                   (magit-section-show closed))))
             (borg--render (current-buffer))
             (when mark
               (borg--goto mark)
               (set-marker (mark-marker) (point)))
             (borg--goto point))
           ;; An active region stays for the accept that follows.
           (setq deactivate-mark nil)
           (message (if (cdr drafts)
                        "Look at what they would do, then accept them"
                      "Look at what it would do, then accept it")))
          ((let ((max-mini-window-height 1.0))
             (y-or-n-p (if (cdr drafts)
                           (concat (mapconcat #'borg--step-line drafts "")
                                   (format "Accept these %d steps? " (length drafts)))
                         (format "Accept: %s? " (alist-get 'title (nth 1 (car drafts)))))))
           (let ((changed 0))
             (pcase-dolist (`(,cube ,item ,draft ,_) drafts)
               ;; Events are handled while a prompt is open.
               (if (eq draft (borg--draft cube (alist-get 'id item)))
                   (borg--answer cube item "accept" nil (nth 2 draft))
                 (cl-incf changed)))
             (deactivate-mark)
             (unless (zerop changed)
               (message "What %d of them would do has changed.  Look at them again"
                        changed)))))))

(defun borg-accept (&optional comment)
  "Accept the step to approve, the result, or the plan at point.
A step is accepted only while this buffer shows what it would do, and
borg carries out only that.  Accepting a result closes its directive,
and accepting a plan lets its drone build.
With a prefix argument COMMENT, write a comment for the drone in a
buffer, from which the accept goes.  A notice is closed.

On the heading of a directive or of a cube, accept the steps to approve
under it, and with an active region those that it touches.  The first
call opens those that do not show what they would do, and the next one
accepts them all after one question."
  (interactive "P")
  (let ((section (magit-current-section)))
    (cond ((use-region-p)
           (borg--accept-steps (or (borg--approvals-in-region)
                                   (user-error "No step to approve in the region"))))
          ((and (cl-typep section '(or borg-cube-section borg-directive-section))
                (magit-section-position-in-heading-p section))
           (borg--accept-steps (or (borg--approvals-in section)
                                   (user-error "No step to approve under this heading"))))
          (t (borg--accept-at-point comment)))))

(defun borg-accept-all ()
  "Accept every step to approve in the inbox.
The first call opens those that do not show what they would do, and the
next one accepts them all after one question."
  (interactive)
  (borg--accept-steps (or (and magit-root-section
                               (borg--approvals-in magit-root-section))
                          (user-error "No step to approve in the inbox"))))

(defun borg--accept-at-point (comment)
  "Accept the step to approve, the result, or the plan at point.
With COMMENT, write a comment for the drone in a buffer,
from which the accept goes."
  (pcase-let ((`(,cube . ,item) (borg--item-at-point)))
    (let-alist item
      (pcase .kind
        ((or "question" "turn")
         (user-error "It is answered in words: %s"
                     (substitute-command-keys "\\[borg-answer]")))
        ("approval"
         (let ((section (borg--section-at 'borg-item-section))
               (draft (borg--draft cube .id)))
           (cond ((or (oref section hidden) (not (eq (car draft) 'draft)))
                  (when (eq (car draft) 'failed)
                    (borg--drop-draft cube .id))
                  (magit-section-show section)
                  (borg--render (current-buffer))
                  (message "Look at what it would do, then accept it"))
                 (comment
                  (borg--write-answer
                   cube item "accept" (concat "Your comment on: " .title) "accepts it"
                   ;; borg refuses it where the draft has changed since.
                   (lambda (words done)
                     (borg--answer cube item "accept" (borg--some-words words)
                                   (nth 2 draft) done))))
                 ((y-or-n-p (format "Accept: %s? " .title))
                  ;; Events are handled while a prompt is open.
                  (if (eq draft (borg--draft cube .id))
                      (borg--answer cube item "accept" nil (nth 2 draft))
                    (message "What it would do has changed.  Look at it again"))))))
        ("result"
         (cond (comment
                (borg--write-answer
                 cube item "accept" (concat "Your comment on: " .title)
                 (concat "accepts it and closes " .directive)
                 (lambda (words done)
                   (borg--answer cube item "accept" (borg--some-words words) nil done))))
               ((y-or-n-p (format "Accept the result and close %s? " .directive))
                (borg--answer cube item "accept" nil))))
        ("plan" (borg--accept-plan cube item comment))
        (_ (borg--answer cube item nil nil))))))

(defvar borg-presence-mode)

(defun borg--accept-plan (cube item comment &optional here)
  "Accept ITEM of CUBE's inbox, a plan, after one question.
With COMMENT, write a comment for the drone in a buffer, from which the
accept goes.  HERE is non-nil when you are in the drone's terminal."
  (let-alist item
    (let ((told (lambda (ok)
                  ;; borg types nothing into a terminal you are in.
                  (when (and ok here borg-presence-mode)
                    (message "borg: accepted; %s gets the news with your next prompt in its terminal"
                             .drone)))))
      (cond (comment
             (borg--write-answer
              cube item "accept" (concat "Your comment on: " .title) "accepts it"
              (lambda (words done)
                (borg--answer cube item "accept" (borg--some-words words) nil
                              (lambda (ok) (funcall told ok) (funcall done ok))))))
            ((y-or-n-p (format "Accept the plan of %s for %s? " .drone .directive))
             (borg--answer cube item "accept" nil nil told))))))

(defun borg--plan-here ()
  "Return the plan that the drone of this terminal put up, or nil.
It is a pair of its cube and the inbox item."
  (when-let* (((fboundp 'rexel-block-id))
              (block (rexel-block-id (current-buffer))))
    (seq-some
     (lambda (cube)
       (when-let* ((directive
                    (seq-find (lambda (directive)
                                (seq-some (lambda (drone)
                                            (equal (alist-get 'rex_block drone) block))
                                          (alist-get 'drones directive)))
                              (borg--cube-directives cube)))
                   (item
                    (seq-find (lambda (item)
                                (and (equal (alist-get 'kind item) "plan")
                                     (equal (alist-get 'directive item)
                                            (alist-get 'id directive))))
                              (borg--cube-items cube))))
         (cons cube item)))
     borg--cubes)))

;;;###autoload
(defun borg-accept-plan (&optional comment)
  "Accept the plan that the drone of this terminal put up.
In the inbox, accept the plan at point.  With a prefix argument COMMENT,
write a comment for the drone in a buffer, from which the accept goes.
The plan is found among what `borg-mode' or the inbox has read."
  (interactive "P")
  (pcase-let ((`(,cube . ,item)
               (or (if (derived-mode-p 'borg-inbox-mode)
                       (borg--item-at-point)
                     (borg--plan-here))
                   (user-error "No plan of this terminal's drone waits for you"))))
    (unless (equal (alist-get 'kind item) "plan")
      (user-error "This item is no plan"))
    (borg--accept-plan cube item comment (not (derived-mode-p 'borg-inbox-mode)))))

(defun borg-refuse ()
  "Refuse the step to approve at point, with a comment for the drone.
For a result, say what is missing, which opens its directive again, and
for a plan what to change.
The words are written in a buffer, from which the answer goes."
  (interactive)
  (pcase-let ((`(,cube . ,item) (borg--item-at-point)))
    (pcase (alist-get 'kind item)
      ("approval"
       (borg--write-answer
        cube item "refuse"
        (concat "Why you refuse: " (alist-get 'title item) " (may be empty)") "refuses it"
        (lambda (why done)
          (borg--answer cube item "refuse" (and (not (string-empty-p why)) why) nil done))))
      ((or "result" "plan")
       (borg-answer))
      ((or "question" "turn")
       (user-error "It is answered in words: %s"
                   (substitute-command-keys "\\[borg-answer]")))
      (_ (user-error "A notice closes by itself, or with %s"
                     (substitute-command-keys "\\[borg-accept]"))))))

(defun borg-answer ()
  "Answer the item at point in words.
For a question, give the answer.  To a drone that waits for your words,
say them.  For a step to approve, say your words in place of an accept
or a refusal: the drone gets them, and the step is left undone.  For a
result, say what is missing, which opens its directive again.  For a
plan, say what to change, and its drone puts it up again.
The words are written in a buffer, from which the answer goes."
  (interactive)
  (pcase-let ((`(,cube . ,item) (borg--item-at-point)))
    (pcase (alist-get 'kind item)
      ("question"
       (borg--write-answer cube item "answer"
                           (concat "Your answer to: " (alist-get 'title item)) "answers"
                           (lambda (words done)
                             (borg--answer cube item nil (borg--some-words words) nil done))))
      ("turn"
       (borg--write-answer cube item "words"
                           (concat "Your words for " (alist-get 'drone item)) "sends them"
                           (lambda (words done)
                             (borg--answer cube item nil (borg--some-words words) nil done))))
      ("approval"
       (borg--write-answer cube item "words" (concat "Your words on: " (alist-get 'title item))
                           "sends them and leaves it undone"
                           (lambda (words done)
                             (borg--answer cube item nil (borg--some-words words) nil done))))
      ("plan"
       (borg--write-answer cube item "change" (concat "What to change in: " (alist-get 'title item))
                           "sends it"
                           (lambda (words done)
                             (borg--answer cube item nil (borg--some-words words) nil done))))
      ("result"
       (let-alist item
         (borg--write-answer cube item "missing" (concat "What is missing in: " .title)
                             (concat "opens " .directive " again")
                             (lambda (words done)
                               (borg--answer cube item nil (borg--some-words words) nil done)))))
      (_ (user-error "A notice closes by itself, or with %s"
                     (substitute-command-keys "\\[borg-accept]"))))))

(defun borg-show-draft ()
  "Show the changes that the step to approve at point would make.
Those of commits are shown as magit shows their range, and those of files
that are not committed yet in the magit status of their tree.  A step
without changes in a repository of this machine is shown in `diff-mode',
as borg printed it, and so is each one where Emacs has no magit.
With point in a file of the diff, go to that file."
  (interactive)
  (pcase-let* ((`(,cube . ,item) (borg--item-at-point))
               (id (alist-get 'id item))
               (dir (alist-get 'dir (borg--directive cube (alist-get 'directive item))))
               (file (borg--at 'borg-file-section))
               (draft (borg--draft cube id)))
    (cond ((not (equal (alist-get 'kind item) "approval"))
           (user-error "Only a step to approve has a draft"))
          ((eq (car draft) 'draft) (borg--show-draft draft dir file))
          (t (borg--read-draft cube id (lambda (draft)
                                         (borg--show-draft draft dir file)))))))

(defun borg--show-draft (draft dir file)
  "Show DRAFT, as `borg--draft' returns it, and in it FILE unless that is nil.
DIR is the directory of its directive."
  (pcase-let* ((`(draft ,text ,_ ,item) draft)
               (range (alist-get 'range item)))
    (if-let* (((string-match-p "^diff --git " text))
              (repo (borg--magit-repo item)))
        (with-current-buffer
            (let ((default-directory repo))
              (if range
                  (magit-diff-range range (car (magit-diff-arguments)))
                (magit-status-setup-buffer)))
          (when file
            (borg--goto-file file)))
      (pop-to-buffer (get-buffer-create "*borg-draft*"))
      (let ((inhibit-read-only t))
        (erase-buffer)
        (insert text)
        (goto-char (point-min)))
      (diff-mode)
      (setq buffer-read-only t)
      (when (and dir (file-directory-p dir))
        (setq default-directory (file-name-as-directory dir)))
      (when file
        (if (let ((case-fold-search nil))
              (re-search-forward (format "^diff --git .* b/%s$" (regexp-quote file)) nil t))
            (beginning-of-line)
          (message "borg: %s is not found in this diff" file))))))

(defun borg--magit-repo (item)
  "Return the directory in which magit shows what ITEM, a step, is about.
Return nil where that is in no repository of this machine, and where
Emacs has no magit.  ITEM is as borg shows it in full."
  (let-alist item
    (and .repo (not .host) (file-directory-p .repo)
         (require 'magit nil t)
         (file-name-as-directory .repo))))

(defun borg--goto-file (file)
  "Open the changes of FILE in the current buffer, which is magit's, and go there.
Say so where magit does not list the file."
  (if-let* ((section
             (or (borg--magit-file file)
                 ;; The status lists the files git does not track once
                 ;; that list is opened.
                 (when-let* ((untracked (magit-get-section '((untracked) (status)))))
                   (magit-section-show untracked)
                   (borg--magit-file file)))))
      (progn
        (dolist (closed (magit-section-lineage section t))
          (when (oref closed hidden)
            (magit-section-show closed)))
        (goto-char (oref section start)))
    (message "borg: magit does not list %s here" file)))

(defun borg--magit-file (file)
  "Return the section of FILE in the current buffer, which is magit's, or nil."
  (let (found)
    (magit-map-sections
     (lambda (section)
       (when (and (magit-section-match 'file section)
                  (not (magit-section-match [file diffstat] section))
                  (equal (oref section value) file))
         (setq found section))))
    found))

(defun borg--show-commit ()
  "Show the commit at point, of a step to approve, in magit."
  (pcase-let* ((`(,cube . ,item) (borg--item-at-point))
               (`(draft ,_ ,_ ,full) (borg--draft cube (alist-get 'id item)))
               (default-directory (or (borg--magit-repo full)
                                      (user-error "Magit does not reach the repository of this commit"))))
    (magit-show-commit (borg--at 'borg-commit-section)
                       (car (magit-diff-arguments 'magit-revision-mode)))))

;;; The overview

(define-derived-mode borg-overview-mode borg-section-mode "Borg"
  "Mode of the buffer that shows your directives, their drones and the areas.

\\{borg-overview-mode-map}"
  :interactive nil
  (setq borg--insert #'borg--insert-overview)
  (setq header-line-format
        (substitute-command-keys
         (concat " \\<borg-overview-mode-map>\\[borg-visit] terminal"
                 "  \\[borg-record] record  \\[borg-new] new directive"
                 "  \\[borg-close] close  \\[borg-inbox] inbox"))))

;;;###autoload
(defun borg-overview ()
  "Show your directives with their drones, and the areas."
  (interactive)
  (borg--show "*borg*" #'borg-overview-mode))

(defun borg-close (&optional no-teardown)
  "Close the directive at point and everything requested under it.
Its drones end and its worktrees are removed, each after the teardown
command of its area.  With a prefix argument NO-TEARDOWN, they are
removed without it."
  (interactive "P")
  (pcase-let* ((`(,cube . ,directive) (or (borg--at 'borg-directive-section)
                                          (user-error "No directive here")))
               (id (alist-get 'id directive)))
    (when (y-or-n-p (format "Close the directive %s and end its drones%s? " id
                            (if no-teardown ", without the teardown command" "")))
      (borg--call `("close" ,@(and no-teardown '("--no-teardown")) ,id
                    "--cube" ,(borg--cube-name cube))
                  (lambda (_ok text)
                    (message "borg: %s" text)
                    (borg--read cube))))))

(defun borg--insert-overview ()
  "Insert the directives and the areas of every cube."
  (magit-insert-section (magit-section)
    (unless borg--cubes
      (borg--insert-unread))
    (dolist (cube borg--cubes)
      (magit-insert-section (borg-cube-section cube)
        (magit-insert-heading
          (concat (propertize (borg--cube-name cube) 'font-lock-face 'magit-section-heading)
                  (and-let* ((count (length (borg--cube-items cube)))
                             ((> count 0)))
                    (propertize (format "  %d in your inbox" count)
                                'font-lock-face 'warning))))
        (when-let* ((error (borg--cube-error cube)))
          (borg--insert-text error 'error))
        (let ((open (seq-remove (lambda (directive)
                                  (equal (alist-get 'state directive) "closed"))
                                (borg--cube-directives cube))))
          (if (not open)
              (borg--insert-text "No directives." 'shadow)
            (dolist (directive open)
              (unless (alist-get 'parent directive)
                (borg--insert-directive cube directive open 1)))))
        (when-let* ((areas (borg--cube-areas cube)))
          (magit-insert-section (magit-section 'areas)
            (magit-insert-heading "  Areas")
            (dolist (area areas)
              (let-alist area
                (insert "    " .name (borg--shadow "  " (or .description "")) "\n")))))
        (insert "\n")))))

(defun borg--insert-directive (cube directive all depth)
  "Insert DIRECTIVE of CUBE at DEPTH, with its drones and its requests.
ALL are the directives to look for its requests in."
  (let ((indent (make-string (* 2 depth) ?\s)))
    (magit-insert-section (borg-directive-section (cons cube directive))
      (let-alist directive
        (magit-insert-heading
          (concat indent
                  (propertize .id 'font-lock-face 'magit-section-heading)
                  "  "
                  (if (borg--parked-p cube .id)
                      (propertize "parked" 'font-lock-face 'warning)
                    .state)
                  (and .area (borg--shadow "  " .area))
                  (borg--shadow "  "
                                (if .host
                                    (concat .dir " on " .host)
                                  (abbreviate-file-name .dir))
                                (if .workspace (format " (%s)" .workspace) ""))
                  (and .grants
                       (borg--shadow "  granted: " (string-join .grants ", ")))))
        (dolist (drone .drones)
          (borg--insert-drone cube drone (concat indent "  ")))
        (dolist (other all)
          (when (equal (alist-get 'parent other) .id)
            (borg--insert-directive cube other all (1+ depth))))))))

(defun borg--insert-drone (cube drone indent)
  "Insert DRONE of CUBE after INDENT."
  (magit-insert-section (borg-drone-section (cons cube drone))
    (let-alist drone
      (let ((state (if (member .status '(nil "")) .activity .status)))
        (magit-insert-heading
          (concat indent .designation "  "
                  (propertize state 'font-lock-face
                              (pcase state
                                ("working" 'success)
                                ((or "blocked" "error") 'error)
                                (_ 'shadow)))
                  (and (equal state "blocked") .status_detail
                       (concat ": " .status_detail))
                  (borg--shadow "  " .harness (if .model (concat " " .model) "")
                                (if .effort (concat " " .effort) "")
                                (if .size (concat " (" .size ")") ""))
                  (cond (.clone_of (borg--shadow "  a clone of " .clone_of ", answers a question"))
                        (.question (borg--shadow "  answers a question")))))))))

;;; Terminals

(defun borg-show-block (session block &optional host)
  "Show the terminal of the Rex BLOCK of SESSION, with rexel.
A session that Emacs is not attached to is attached first.  HOST is the
name Rex has for the machine of the session, nil for this one."
  (unless (require 'rexel nil t)
    (user-error "Showing a drone's terminal needs rexel"))
  (if-let* ((buffer (rexel-block-buffer block)))
      (pop-to-buffer buffer)
    (unless (and (fboundp 'rexel--connect-directory)
                 (fboundp 'rexel--connect)
                 (fboundp 'rexel--hosts)
                 (fboundp 'rexel--with-session)
                 (fboundp 'rexel--pop-to-block))
      (user-error "Attach to the drone's Rex session first, with `rexel-attach'"))
    (when (fboundp 'ghostel-ensure-module)
      (ghostel-ensure-module))
    (let ((default-directory (expand-file-name "~/"))
          (show (lambda (conn)
                  (rexel--with-session
                   conn session
                   (lambda (_view)
                     (unless (rexel--pop-to-block conn block)
                       (message "borg: the terminal is gone")))))))
      (if host
          (rexel--connect (or (assoc host (rexel--hosts))
                              (user-error "No Rex server known for %s" host))
                          show)
        (rexel--connect-directory show)))))

(defun borg-visit ()
  "Show the terminal of the drone at point.
On an inbox item that is the drone that raised it, and on a directive
the drone that holds it.  Where that drone has ended, show the record of
the directive, as `borg-record' does.
On a commit of a step to approve, show the commit in magit, and on a
file of its diff, show the file's changes as `borg-show-draft' does."
  (interactive)
  (cond ((borg--at 'borg-file-section) (borg-show-draft))
        ((borg--at 'borg-commit-section) (borg--show-commit))
        (t (borg--visit-drone))))

(defun borg--visit-drone ()
  "Show the terminal of the drone at point, or the record of its directive."
  (pcase-let* ((`(,_ . ,drone)
                (or (borg--at 'borg-drone-section)
                    (pcase (borg--at 'borg-item-section)
                      (`(,cube . ,item)
                       (cons cube (borg--drone cube (alist-get 'directive item)
                                               (alist-get 'drone item)))))
                    (pcase (borg--at 'borg-directive-section)
                      (`(,cube . ,directive)
                       (cons cube (borg--drone cube (alist-get 'id directive) nil))))
                    (user-error "No drone here"))))
    (cond (drone
           (funcall borg-show-block-function
                    (alist-get 'rex_session drone) (alist-get 'rex_block drone)
                    (alist-get 'host drone)))
          ((borg--at 'borg-directive-section) (borg-record))
          (t (user-error "Its drone has ended")))))

(defun borg--drone (cube directive designation)
  "Return the drone DESIGNATION of DIRECTIVE in CUBE, as borg lists it.
Without DESIGNATION, or when that drone has ended, return the drone that
holds the directive."
  (let ((drones (alist-get 'drones (borg--directive cube directive))))
    (or (seq-find (lambda (drone) (equal (alist-get 'designation drone) designation))
                  drones)
        (seq-find (lambda (drone) (not (alist-get 'question drone))) drones))))

;;; The record of a directive

(defvar-local borg--record nil
  "What this buffer shows: (CUBE ID RECORD ERROR).
RECORD is what `borg record' printed of the directive ID of CUBE, and
ERROR why it printed nothing; both are nil while it is read.")

(define-derived-mode borg-record-mode borg-section-mode "Borg-Record"
  "Mode of a buffer that shows what happened in a directive, oldest first.

\\{borg-record-mode-map}"
  :interactive nil
  (setq borg--insert #'borg--insert-record)
  (setq-local revert-buffer-function
              (lambda (&rest _) (borg--read-record (current-buffer))))
  (setq header-line-format
        (substitute-command-keys
         (concat " \\<borg-record-mode-map>\\[borg-visit] terminal"
                 "  \\[borg-close] close  \\[revert-buffer] read again"
                 "  \\[borg-inbox] inbox  \\[borg-overview] overview"))))

(defun borg-record ()
  "Show what happened in the directive at point, oldest first.
That is what you and its asker said, the entries of its record, its
inbox items and what became of them, and its drones."
  (interactive)
  (pcase-let* ((`(,cube . ,directive) (or (borg--at 'borg-directive-section)
                                          (user-error "No directive here")))
               (id (alist-get 'id directive))
               (buffer (get-buffer-create
                        (format "*borg-record: %s %s*" (borg--cube-name cube) id))))
    (with-current-buffer buffer
      (unless (derived-mode-p 'borg-record-mode)
        (borg-record-mode)
        (setq borg--record (list cube id nil nil))
        (borg--render buffer)))
    (borg--read-record buffer)
    (pop-to-buffer-same-window buffer)))

(defvar-local borg--record-read nil
  "The latest reading of the record this buffer shows.
What an earlier one reads is not shown.")

(defun borg--read-record (buffer)
  "Read the record that BUFFER shows again, and show it."
  (pcase-let ((`(,cube ,id . ,_) (buffer-local-value 'borg--record buffer))
              (read (list 'reading)))
    (with-current-buffer buffer
      (setq borg--record-read read))
    (borg--call-json (list "record" id "--cube" (borg--cube-name cube) "--json")
                     (lambda (ok answer)
                       (when (and (buffer-live-p buffer)
                                  (eq (buffer-local-value 'borg--record-read buffer) read))
                         (with-current-buffer buffer
                           (setq borg--record (if ok
                                                  (list cube id answer nil)
                                                (list cube id nil answer))))
                         (borg--render buffer))))))

(defun borg--insert-record ()
  "Insert the record of the directive that this buffer shows."
  (pcase-let ((`(,cube ,id ,record ,error) borg--record))
    (magit-insert-section (borg-directive-section
                           (cons cube (or (borg--directive cube id) `((id . ,id)))))
      (magit-insert-heading
        (concat (propertize id 'font-lock-face 'magit-section-heading)
                (and record (concat "  " (alist-get 'state record)))))
      (cond (error (borg--insert-text error 'error))
            ((not record) (borg--insert-text "Reading the record…" 'shadow))
            (t (insert "\n")
               (seq-do-indexed #'borg--insert-entry (alist-get 'entries record)))))))

(defun borg--insert-entry (entry index)
  "Insert ENTRY of a directive's record, which is the INDEXth."
  (let-alist entry
    (let ((text (and .text (not (string-empty-p .text)) .text)))
      (magit-insert-section (entry index)
        (magit-insert-heading
          (concat "  " (borg--shadow (borg--when .at)) "  "
                  (pcase .kind
                    ("item" (let-alist .item
                              (concat (format "item %d, " .id) (borg--item-kind .kind)
                                      " from " .drone
                                      ;; The text of a question is all of it.
                                      (and (not text) (concat ": " .title)))))
                    ((or "started" "ended") (concat .who " " .kind))
                    ("words" .who)
                    (_ (concat .who ", " .kind)))))
        (when .item
          (let-alist .item
            (borg--insert-text
             (cond ((not .closed) "It waits for you.")
                   ((and (equal .verdict "moot") .answer)
                    (format "moot %s: %s" (borg--when .closed) .answer))
                   (t (format "%s %s" .verdict (borg--when .closed))))
             'shadow)))
        (when text
          (borg--insert-text (borg--fontify-markdown text)))
        (insert "\n")))))

(defun borg--when (time)
  "Return TIME, as borg prints it, as a date and a time of day."
  (format-time-string "%Y-%m-%d %H:%M" (encode-time (iso8601-parse time))))

;;; Words for a drone

(defvar-local borg--words-send nil
  "The function that sends the words written in this buffer.
It is called with the words and with a function to call with whether
they went, and signals an error for words that it does not send.")

(defvar-local borg--sending nil
  "Non-nil while the words written in this buffer are being sent.")

(defvar-local borg--words-options nil
  "The function that shows the options of what this buffer's words start.
It is nil where they have none.")

(defun borg--write-words (name header does send)
  "Show the buffer NAME to write words for a drone in.
HEADER says what they are for, and DOES what sending them does; with DOES
nil the header names no keys.  SEND sends them, as `borg--words-send'
says.  The words are written in `markdown-ts-mode' where Emacs has that
mode and its grammars, and else in `text-mode'.  A buffer that is there
already keeps its words and its modes, and takes HEADER, DOES and SEND in
place of its own."
  (pop-to-buffer (get-buffer-create name))
  (unless borg-words-mode
    (if (borg--markdown-p 'markdown-ts-mode)
        (markdown-ts-mode)
      (text-mode))
    (borg-words-mode))
  (setq borg--words-send send)
  (borg--words-header does header))

(defun borg--words-header (does header)
  "Have the header of this buffer say what sending its words DOES, and HEADER.
With DOES nil, it says HEADER alone."
  (setq header-line-format
        (concat " "
                (and does
                     (concat (substitute-command-keys
                              (concat "\\<borg-words-mode-map>\\[borg-words-send] " does
                                      ", \\[borg-words-cancel] cancels."))
                             "  "))
                (string-replace "%" "%%" header))))

(defvar-keymap borg-words-mode-map
  "C-c C-c" #'borg-words-send
  "C-c C-k" #'borg-words-cancel
  "C-c C-o" #'borg-words-options)

(define-minor-mode borg-words-mode
  "Minor mode for writing words for a drone.

\\{borg-words-mode-map}"
  :interactive nil
  (cond (borg-words-mode
         ;; Its keys come before those of other minor modes, such as the
         ;; one of `markdown-ts-mode' for a table.
         (setf (alist-get 'borg-words-mode minor-mode-overriding-map-alist)
               borg-words-mode-map))
        (t
         (setf (alist-get 'borg-words-mode minor-mode-overriding-map-alist nil t) nil)
         (kill-local-variable 'header-line-format))))

(defun borg-words-send ()
  "Send the words that this buffer holds.
While they are being sent, the buffer is read-only."
  (interactive nil borg-words-mode)
  (when borg--sending
    (user-error "These words are being sent"))
  (let ((buffer (current-buffer))
        ended)
    (funcall borg--words-send (string-trim (buffer-string))
             (lambda (ok)
               (setq ended t)
               (when (buffer-live-p buffer)
                 (with-current-buffer buffer
                   (setq borg--sending nil
                         buffer-read-only nil)
                   (when ok
                     (if-let* ((window (get-buffer-window buffer t))
                               ((not (eq window (selected-window)))))
                         ;; She has gone on to another window meanwhile.
                         (with-selected-window window
                           (borg-words-cancel))
                       (borg-words-cancel)))))))
    ;; The send may have ended already, as where the borg program is missing.
    (unless ended
      (setq borg--sending t
            buffer-read-only t))))

(defun borg-words-options ()
  "Change the options of what the words in this buffer start.
The words of a directive have them: the menu of `borg-new' is shown with
the options that were chosen for it."
  (interactive nil borg-words-mode)
  (unless borg--words-options
    (user-error "These words have no options"))
  (when borg--sending
    (user-error "These words are being sent"))
  (funcall borg--words-options))

(defun borg-words-cancel ()
  "Drop the words in this buffer, unless they are being sent."
  (interactive nil borg-words-mode)
  (when borg--sending
    (user-error "These words are being sent"))
  (if-let* ((window (get-buffer-window (current-buffer) t)))
      (quit-window t window)
    (kill-buffer (current-buffer))))

;;; Starting a directive

(defun borg--read-cube (prompt initial-input history)
  "Read the name of a cube with PROMPT, INITIAL-INPUT and HISTORY."
  (completing-read prompt (mapcar #'borg--cube-name borg--cubes)
                   nil nil initial-input history))

(defun borg--read-area (prompt initial-input history)
  "Read the name of an area with PROMPT, INITIAL-INPUT and HISTORY.
The areas of all cubes are offered."
  (completing-read prompt
                   (delete-dups
                    (mapcan (lambda (cube)
                              (mapcar (lambda (area) (alist-get 'name area))
                                      (borg--cube-areas cube)))
                            borg--cubes))
                   nil nil initial-input history))

(defun borg--read-workflow (prompt initial-input history)
  "Read the name of a workflow with PROMPT, INITIAL-INPUT and HISTORY.
The workflows of all cubes are offered."
  (completing-read prompt
                   (delete-dups
                    (mapcan (lambda (cube) (copy-sequence (borg--cube-workflows cube)))
                            borg--cubes))
                   nil nil initial-input history))

(defun borg--read-dir (prompt initial-input history)
  "Read a directive's directory with PROMPT, INITIAL-INPUT and HISTORY.
With a machine named in the menu, the directory is one on that machine
and read as text."
  (if (seq-some (lambda (arg) (string-prefix-p "--host=" arg))
                (transient-get-value))
      (read-string prompt initial-input history)
    (transient-read-existing-directory prompt initial-input history)))

(defun borg--area-of (dir cube)
  "Return the area of CUBE that has a project which holds DIR.
The value is a cons of the area's name and that project, or nil.  Of
several projects that hold DIR the deepest one counts, and none when two
areas name it.  Projects on other machines do not count."
  (let (name at shared)
    (dolist (area (borg--cube-areas cube))
      (let-alist area
        (unless .host
          (dolist (project .projects)
            (when (file-in-directory-p dir project)
              (cond ((or (null at) (> (length project) (length at)))
                     (setq name .name at project shared nil))
                    ((and (= (length project) (length at))
                          (not (equal .name name)))
                     (setq shared t))))))))
    (and at (not shared) (cons name at))))

(defun borg--new-value ()
  "Return what the menu of `borg-new' starts with.
With a prefix argument that is the cube's directory.  In a project of an
area of the default cube it is that project and area.  Where that cube
has a directory, it is nothing, and the directive starts there.  Else it
is the directory of the current project, or the current directory."
  (let* ((dir (expand-file-name default-directory))
         (cube (seq-find #'borg--cube-default borg--cubes))
         ;; borg runs on this machine.
         (area (and cube (not (file-remote-p dir)) (borg--area-of dir cube))))
    (cond (current-prefix-arg '("--cube-dir"))
          ((file-remote-p dir) nil)
          (area (list (concat "--dir=" (abbreviate-file-name (cdr area)))
                      (concat "--area=" (car area))))
          ((and cube (borg--cube-dir cube)) nil)
          (t (list (concat "--dir="
                           (abbreviate-file-name
                            (if-let* ((project (project-current)))
                                (project-root project)
                              dir))))))))

(defun borg--read-grants (prompt _initial-input history)
  "Read grants one by one with PROMPT and HISTORY, up to an empty one.
A space is typed as such: a command that is granted has them."
  (let ((minibuffer-local-completion-map
         (define-keymap :parent minibuffer-local-completion-map
           "SPC" #'self-insert-command))
        grants grant)
    (while (not (string-empty-p
                 (setq grant (completing-read
                              (format "%s(%s; empty to end) " prompt
                                      (if grants (string-join (reverse grants) ", ") "none"))
                              '("commit" "land" "push" "pr" "run:")
                              nil nil nil history))))
      (push grant grants))
    (nreverse grants)))

(defun borg--read-reviews (prompt initial-input history)
  "Read the reviews of a directive with PROMPT, INITIAL-INPUT and HISTORY.
They are written as a workflow names them, with commas between them, as in
\"other?,claude:xl:max\"; \"none\" alone is for no reviews.  A question
mark is typed as such."
  (let ((crm-local-completion-map
         (define-keymap :parent crm-local-completion-map
           "?" #'self-insert-command)))
    (string-join (completing-read-multiple
                  prompt '("other" "other?" "claude" "codex" "pi" "agy" "none")
                  nil nil initial-input history)
                 ",")))

(defun borg--new-runs-on ()
  "Return the heading of what a drone runs on, in the menu of `borg-new'.
It names what the cube picks where the menu names nothing."
  (let* ((name (transient-arg-value "--cube=" (transient-get-value)))
         (cube (seq-find (if name
                             (lambda (cube) (equal (borg--cube-name cube) name))
                           #'borg--cube-default)
                         borg--cubes)))
    (let-alist (and cube (borg--cube-start cube))
      (if .size
          (format "It runs on %s at the effort %s, or on what its area or you name"
                  (if .harness
                      (format "%s %s (size %s)" .harness .model .size)
                    (format "a model of the size %s" .size))
                  .effort)
        "What it runs on"))))

;;;###autoload (autoload 'borg-new "borg" nil t)
(transient-define-prefix borg-new ()
  "Start a directive with a drone.
In a project of an area, the menu starts with that project and area.
Elsewhere the directive starts in the cube's directory, when the cube has
one, and else in the current project or directory.  With a prefix
argument the menu asks for the cube's directory, wherever you are."
  :value #'borg--new-value
  :incompatible '(("--cube-dir" "--dir=") ("--cube-dir" "--area=")
                  ("--size=" "--model="))
  ["A directive"
   ("-d" "Directory" "--dir=" :reader borg--read-dir)
   ("-D" "In the cube's directory" "--cube-dir")
   ("-o" "On another machine, as Rex names it" "--host=")
   ("-w" "In a worktree of its own, taken from the directory" "--worktree")
   ("-a" "Area" "--area=" :reader borg--read-area)
   ("-n" "Name" "--name=")
   ("-g" "Done without asking you" "--grant="
    :multi-value repeat :reader borg--read-grants)
   ("-W" "Workflow, when not its area's or the cube's" "--workflow="
    :reader borg--read-workflow)
   ("-r" "Reviews, when not its workflow's" "--reviews=" :reader borg--read-reviews)
   ("-c" "Cube, when not the default one" "--cube=" :reader borg--read-cube)]
  [:description borg--new-runs-on
   ("-s" "Size of model" "--size=" :choices ("s" "m" "l" "xl"))
   ("-e" "Effort" "--effort=" :choices ("low" "medium" "high" "xhigh" "max"))
   ("-H" "Harness" "--harness=" :choices ("claude" "codex" "pi" "agy"))
   ("-m" "Model, in place of a size" "--model=")]
  [("c" "Write its words" borg-new-words)]
  (interactive)
  ;; The cubes and their areas are read for the menu to offer.
  (unless borg-mode
    (borg-mode 1))
  (transient-setup 'borg-new))

(defun borg-new-words (args)
  "Write the words of a directive that `borg new' starts with ARGS.
The header of their buffer says what the directive would start with, as
`borg new --dry-run' says, or why it would not start.  In the buffer,
\\<borg-words-mode-map>\\[borg-words-send] starts the directive, \\[borg-words-cancel] drops the words, and
\\[borg-words-options] shows the menu of `borg-new' again, to change ARGS."
  (interactive (list (transient-args 'borg-new)))
  (let* ((menu args)
         (args (borg--new-args args))
         (send (lambda (words done)
                 (borg--new args words done))))
    (borg--write-words "*borg-directive*" "Your words for the drone." nil send)
    (setq borg--words-options
          (lambda ()
            ;; The menu holds MENU also where a value was saved or set for it.
            (transient-setup 'borg-new nil nil
                             :init-value (lambda (prefix) (oset prefix value menu)))))
    (let ((buffer (current-buffer)))
      (borg--call-json
       `("new" "--dry-run" ,@args "--json")
       (lambda (ok answer)
         ;; The buffer may be gone, or shown again for other arguments.
         (when (and (buffer-live-p buffer)
                    (eq (buffer-local-value 'borg--words-send buffer) send))
           (with-current-buffer buffer
             (borg--words-header nil
                                 (if ok
                                     (borg--starts-with answer)
                                   (propertize (concat "It would not start: " answer)
                                               'face 'error))))))))))

(defun borg--new-args (args)
  "Return ARGS of the menu of `borg-new', with the directory expanded.
A directory on another machine stays as it was named."
  (if (seq-some (lambda (arg) (string-prefix-p "--host=" arg)) args)
      args
    (mapcar (lambda (arg)
              (if (string-prefix-p "--dir=" arg)
                  (concat "--dir=" (expand-file-name (substring arg 6)))
                arg))
            args)))

(defun borg--starts-with (answer)
  "Say in one line what a directive would start with, as borg printed it in ANSWER.
What its drone runs on comes first, then its reviews, its workflow, where
it starts, and its grants."
  (let-alist answer
    (string-join
     (delq nil
           (list (concat .runs.harness "/" (or .runs.model "default") " " .runs.effort
                         (and (or .runs.size .runs.subscription)
                              (concat " (" (string-join (delq nil (list .runs.size .runs.subscription))
                                                        ", ")
                                      ")")))
                 (if .reviews
                     (concat "reviews " (mapconcat #'borg--review .reviews " "))
                   "no reviews")
                 (concat .workflow (and .plan ", plan first"))
                 (concat (and (equal .workspace "worktree") "worktree of ")
                         (if .host (concat .dir " on " .host) (abbreviate-file-name .dir))
                         (and .area (concat ", area " .area)))
                 (and .grants (concat "grants " (string-join .grants ", ")))))
     " · ")))

(defun borg--review (review)
  "Return REVIEW of a directive's work in the way a workflow names one.
After who reviews come the size, or the model that takes its place, and
the effort that the drone of the review is picked by."
  (let-alist review
    (string-join (delq nil (list (concat .by (and .optional "?")) (or .size .model) .effort))
                 ":")))

(defun borg--new (args words done)
  "Start a directive with ARGS of `borg new' and WORDS.
Call DONE with whether it started."
  (when (string-empty-p words)
    (user-error "A directive starts with your words"))
  (message "borg: starting a drone…")
  (borg--call-json
   `("new" ,@args "--json" "-")
   (lambda (ok answer)
     (funcall done ok)
     (if ok
         (borg--started answer)
       (message "borg: %s" answer)))
   words))

(defun borg--started (answer)
  "Say which drone started, as borg printed it in ANSWER, and show its terminal."
  (let-alist answer
    (message "borg: %s started for %s in %s%s" .drone .directive
             (if .host (concat .dir " on " .host) (abbreviate-file-name .dir))
             (if .text (concat "\n" .text) ""))
    (funcall borg-show-block-function .rex_session .rex_block .host)))

;;;###autoload
(defun borg-area-add (dir &optional cube)
  "Start a drone in DIR that proposes an area for it.
DIR is read, with the directory of the current project to take.  With a
prefix argument, read the CUBE the area is for; else it is the default
cube.  What the drone proposes waits in the inbox."
  (interactive
   (list (read-directory-name "Area for the directory: "
                              (if-let* ((project (project-current)))
                                  (project-root project)
                                default-directory)
                              nil t)
         (and current-prefix-arg (borg--read-cube "Cube: " nil nil))))
  ;; borg runs on this machine.
  (when (file-remote-p dir)
    (user-error "An area on another machine is written in its area.md"))
  (unless borg-mode
    (borg-mode 1))
  (message "borg: starting a drone…")
  (borg--call-json `("area" "add" ,(expand-file-name dir) "--json"
                     ,@(and cube (not (string-empty-p cube)) (list "--cube" cube)))
                   (lambda (ok answer)
                     (if ok
                         (borg--started answer)
                       (message "borg: %s" answer)))))

;;; Settings

(defvar-local borg--config-starts nil
  "Arguments of `borg new' for a directive this buffer's settings hold for.")

(defun borg--config-files (listed)
  "Return the files there are that hold settings, from how borg LISTED the cubes.
Each is a list of what the file is called, the file, and the arguments
that have `borg new' start a directive its settings hold for.  The
cube.toml of the default cube comes first."
  (let* ((config (alist-get 'config listed))
         (cubes (alist-get 'cubes listed))
         (default (seq-find (lambda (cube) (alist-get 'default cube)) cubes))
         (shared (expand-file-name "subscriptions.toml" config))
         files)
    (dolist (cube (delq nil (cons default (remq default cubes))))
      (let-alist cube
        (push (list (concat "cube.toml of " .name) (expand-file-name "cube.toml" .home)
                    "--cube" .name)
              files)))
    (when (file-exists-p shared)
      (push (list "subscriptions.toml" shared) files))
    (dolist (file (file-expand-wildcards (expand-file-name "workflows/*.md" config)))
      (let ((name (file-name-base file)))
        (push (list (concat "workflow " name) file "--workflow" name) files)))
    (dolist (cube cubes)
      (let-alist cube
        (dolist (file (file-expand-wildcards (expand-file-name "areas/*/area.md" .home)))
          (let ((area (file-name-nondirectory (directory-file-name (file-name-directory file)))))
            (push (list (format "area %s of %s" area .name) file "--cube" .name "--area" area)
                  files)))))
    (nreverse files)))

(defun borg--config-saved ()
  "Say what a directive would start with that this buffer's settings hold for."
  (borg--call-json
   `("new" "--dry-run" ,@borg--config-starts "--json")
   (lambda (ok answer)
     (if ok
         (message "borg: a directive would start with %s" (borg--starts-with answer))
       (message "borg: a directive would not start: %s" answer)))))

;;;###autoload
(defun borg-config (&optional ask)
  "Visit the settings of the default cube, its cube.toml.
With a prefix argument ASK, read which settings to visit, of the files
there are: the cube.toml of a cube, subscriptions.toml in borg's config
directory, which says what a cube.toml leaves open, a workflow, or the
area.md of an area.
Each time you save the file, the echo area says what a directive would
start with that its settings hold for, as `borg new --dry-run' says, or
why none would start."
  (interactive "P")
  (borg--call-json
   '("cube" "ls" "--json")
   (lambda (ok answer)
     (if (not ok)
         (message "borg: %s" answer)
       (let* ((files (borg--config-files answer))
              (completion-extra-properties
               (list :annotation-function
                     (lambda (name)
                       (concat "  " (abbreviate-file-name (cadr (assoc name files)))))))
              (chosen (cond ((and ask files)
                             (assoc (completing-read (format-prompt "Settings" (caar files))
                                                     files nil t nil nil (caar files))
                                    files))
                            ((alist-get 'cubes answer) (car files)))))
         (if (not chosen)
             (message "borg: you have no cube yet")
           (find-file (cadr chosen))
           (setq borg--config-starts (cddr chosen))
           (add-hook 'after-save-hook #'borg--config-saved nil t)))))))

;;; Presence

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

;;; For other packages

(defun borg-cube-name (cube)
  "Return the name of CUBE."
  (borg--cube-name cube))

(defun borg--of-cubes (function)
  "Return what FUNCTION returns for each cube as pairs of the cube and that."
  (mapcan (lambda (cube)
            (mapcar (lambda (value) (cons cube value)) (funcall function cube)))
          borg--cubes))

(defun borg-directives ()
  "Return the directives that are not closed, of all cubes.
Each is a pair of its cube and what borg prints of it, as in the value
of a `borg-directive-section'."
  (borg--of-cubes (lambda (cube)
                    (seq-remove (lambda (directive)
                                  (equal (alist-get 'state directive) "closed"))
                                (borg--cube-directives cube)))))

(defun borg-items ()
  "Return the inbox items of all cubes.
Each is a pair of its cube and what borg prints of it, as in the value
of a `borg-item-section'."
  (borg--of-cubes #'borg--cube-items))

(defun borg-errors ()
  "Return why borg did not answer, as pairs of a cube and the error."
  (borg--of-cubes (lambda (cube) (ensure-list (borg--cube-error cube)))))

(provide 'borg)
;;; borg.el ends here
