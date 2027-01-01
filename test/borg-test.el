;;; borg-test.el --- Tests for borg.el  -*- lexical-binding: t; -*-

;;; Code:

(require 'ert)
(require 'ert-x)
(require 'cl-lib)
(require 'json)
(require 'borg)

;;; A stand-in for the borg program

(defconst borg-test--program "#!/bin/sh
# Answers from the files beside it, and writes down how it was called.
dir=$(dirname \"$0\")
case \"$1\" in answer|new) [ \"$2\" = --dry-run ] || cat > \"$dir/stdin\" ;; esac
printf '%s\\n' \"$*\" >> \"$dir/calls\"
fail() { if [ -e \"$dir/fail-$1\" ]; then cat \"$dir/fail-$1\" >&2; exit 1; fi; }
case \"$1\" in
  cube) cat \"$dir/cubes.json\" ;;
  ls) fail \"$3\"; cat \"$dir/ls-$3.json\" ;;
  watch) fail \"$3\"; exec tail -n +1 -f \"$dir/events-$3\" ;;
  inbox)
    case \"$2\" in
      --cube) fail \"$3\"; fail \"inbox-$3\"; cat \"$dir/inbox-$3.json\" ;;
      *) fail \"item-$2\"; cat \"$dir/item-$2.json\" ;;
    esac ;;
  new)
    case \"$2\" in
      --dry-run) fail dry-run; cat \"$dir/dry-run.out\" ;;
      *) fail new; cat \"$dir/new.out\" ;;
    esac ;;
  answer|area|close|record) fail \"$1\"; cat \"$dir/$1.out\" ;;
esac
"
  "A shell script that stands in for the borg program.")

(defvar borg-test--dir nil
  "The directory of the stand-in program and its files.")

(defun borg-test--write (name content)
  "Write CONTENT to the file NAME beside the stand-in program.
Anything but a string is written as JSON."
  (let ((file (expand-file-name name borg-test--dir)))
    (with-temp-file file
      (insert (if (stringp content) content (json-encode content))))
    file))

(defun borg-test--calls (&optional prefix)
  "Return how the stand-in program was called, one string for each call.
With PREFIX, return only the calls that begin with it."
  (let ((file (expand-file-name "calls" borg-test--dir)))
    (and (file-exists-p file)
         (with-temp-buffer
           (insert-file-contents file)
           (seq-filter (lambda (call) (string-prefix-p (or prefix "") call))
                       (split-string (buffer-string) "\n" t))))))

(defun borg-test--input ()
  "Return what the stand-in program last read from its standard input."
  (with-temp-buffer
    (insert-file-contents (expand-file-name "stdin" borg-test--dir))
    (buffer-string)))

(defun borg-test--event (&optional kind detail)
  "Have the cube work report an event of KIND with DETAIL."
  (write-region (concat (json-encode `((kind . ,(or kind "inbox.added"))
                                       (detail . ,(or detail "1"))))
                        "\n")
                nil (expand-file-name "events-work" borg-test--dir) t 'silent))

(defmacro borg-test--until (form)
  "Wait until FORM is non-nil, while what borg prints arrives."
  `(let ((deadline (time-add nil 10)))
     (while (and (not ,form) (time-less-p nil deadline))
       (accept-process-output nil 0.02))
     (should ,form)))

(defun borg-test--calling ()
  "Return non-nil while a call of the stand-in program is under way."
  (seq-some (lambda (process)
              (string-match-p "\\`borg\\(-error\\)?\\(<[0-9]+>\\)?\\'" (process-name process)))
            (process-list)))

(defun borg-test--item (id kind title &rest more)
  "Return an inbox item with ID, KIND and TITLE, and MORE fields."
  `((id . ,id) (kind . ,kind) (title . ,title)
    (created . ,(format-time-string "%FT%T%:z" (time-subtract nil 300)))
    ,@more))

(defun borg-test--inbox (&rest items)
  "Put ITEMS in the inbox of the cube work."
  (borg-test--write "inbox-work.json" `((cube . "work") (items . ,(vconcat items)))))

(defun borg-test--drone (designation status session block &rest more)
  "Return a listed drone DESIGNATION with STATUS in the Rex SESSION and BLOCK.
MORE are further fields."
  `((designation . ,designation) (harness . "claude") (activity . "idle") (status . ,status)
    (rex_session . ,session) (rex_block . ,block) ,@more))

(defconst borg-test--directives
  (vector
   `((id . "d1") (state . "open") (depth . 1) (dir . "/src/app") (grants . ["commit"])
     (drones . ,(vector (borg-test--drone "drone-1" "" "session:1" "block:1"))))
   `((id . "d1-api") (state . "delivered") (depth . 2) (parent . "d1") (area . "alpha")
     (dir . "/src/app/.borg/worktrees/d1-api") (workspace . "worktree")
     (drones . ,(vector (borg-test--drone "alpha-2" "blocked" "session:2" "block:2"
                                          '(status_detail . "Allow the tool?")
                                          '(model . "opus") '(effort . "high") '(size . "l")))))
   `((id . "d3") (state . "open") (depth . 1) (dir . "/srv/app") (host . "far")
     (drones . ,(vector (borg-test--drone "drone-3" "" "session:3" "block:3"
                                          '(host . "far")))))
   '((id . "d0") (state . "closed") (depth . 1) (dir . "/src/old") (drones . [])))
  "What the cube work lists as its directives.")

(defmacro borg-test--with-borg (&rest body)
  "Run BODY with the stand-in program and one cube, work.
In BODY, `alerts' holds the notifications and `shown' the terminals that
were shown, newest first."
  (declare (indent 0))
  `(let* ((borg-test--dir (file-name-as-directory (make-temp-file "borg-test" t)))
          (borg-program (borg-test--write "borg" borg-test--program))
          (borg--cubes nil)
          (borg--cubes-read nil)
          (borg-notify t)
          (alerts nil)
          (shown nil)
          (borg-show-block-function (lambda (&rest where) (push where shown))))
     (set-file-modes borg-program #o755)
     (borg-test--write "cubes.json" '((cubes . [((name . "work") (home . "/cubes/work"))])))
     (borg-test--write "ls-work.json"
                       `((cube . "work") (directives . ,borg-test--directives)
                         (areas . [((name . "alpha") (description . "The API"))])))
     (borg-test--inbox)
     (borg-test--write "events-work" "")
     (cl-letf (((symbol-function 'alert)
                (lambda (message &rest args) (push (cons message args) alerts))))
       (unwind-protect
           (progn ,@body)
         (borg-mode -1)
         (dolist (buffer (buffer-list))
           (when (string-prefix-p "*borg" (buffer-name buffer))
             (kill-buffer buffer)))
         ;; Calls that are still under way end before their program goes.
         (borg-test--until (not (borg-test--calling)))
         (delete-directory borg-test--dir t)))))

(defun borg-test--goto (text)
  "Move point to the line of the current buffer that holds TEXT."
  (goto-char (point-min))
  (search-forward text)
  (beginning-of-line))

(defconst borg-test--draft
  "Commit these files on main, in /src/app:\n\n    main.txt\n\ndiff --git a/main.txt b/main.txt\n--- a/main.txt\n+++ b/main.txt\n@@ -1 +1 @@\n-one\n+two\n")

(defun borg-test--approval (&optional draft seal &rest full)
  "Put the approval 12 in the inbox of the cube work.
In full it carries DRAFT, or the usual one, under SEAL, or seal-1, and
the fields FULL, or a repository that is not there."
  (let ((item (borg-test--item 12 "approval" "commit on main: Fix it"
                               '(directive . "d1") '(drone . "drone-1"))))
    (borg-test--inbox item)
    (borg-test--write "item-12.json"
                      `((cube . "work")
                        (items . [(,@item (draft . ,(or draft borg-test--draft))
                                          (seal . ,(or seal "seal-1"))
                                          ,@(or full '((repo . "/src/app"))))])))))

(defun borg-test--open-approval ()
  "Show the inbox, and open the approval 12 until its draft is there."
  (borg-inbox)
  (borg-test--until (= (borg--waiting) 1))
  (set-buffer "*borg-inbox*")
  (borg-test--goto "12 approval")
  (magit-section-show (magit-current-section))
  (borg-test--until (eq (car (borg--draft (car borg--cubes) 12)) 'draft))
  (borg-test--goto "12 approval"))

;;; The inbox

(ert-deftest borg-test-the-inbox-lists-what-waits ()
  (borg-test--with-borg
    (borg-test--inbox
     (borg-test--item 12 "approval" "commit on main: Fix it" '(directive . "d1") '(drone . "drone-1"))
     (borg-test--item 14 "result" "Shipped." '(directive . "d2"))
     (borg-test--item 15 "question" "Postgres or SQLite?" '(directive . "d1") '(drone . "drone-1")
                      '(body . "I recommend Postgres.")))
    (borg-inbox)
    (should borg-mode)
    (borg-test--until (= (borg--waiting) 3))
    (with-current-buffer "*borg-inbox*"
      (let ((text (buffer-string)))
        (should (string-match-p "3 items wait for you" text))
        ;; A directive stands where its first item does.
        (should (string-match-p "^work\n  d1\n +12 approval  commit on main: Fix it  drone-1.*\n +15 question  Postgres or SQLite\\?.*\n  d2\n +14 result  Shipped\\." text))
        ;; An item is closed until it is opened.
        (should-not (string-match-p "I recommend Postgres" text)))
      (borg-test--goto "15 question")
      (magit-section-show (magit-current-section))
      (should (string-match-p "^ +d1 is parked on this\\.\n\n +I recommend Postgres\\." (buffer-string))))
    (should (string-match-p "borg:3" borg-mode-line))
    (should (memq 'borg-mode-line global-mode-string))
    ;; What was there already raises no notification.
    (should-not alerts)

    (let ((watches (mapcar #'borg--cube-watch borg--cubes)))
      (should (seq-every-p #'process-live-p watches))
      (borg-mode -1)
      (should (equal borg-mode-line ""))
      (should-not (memq 'borg-mode-line global-mode-string))
      (should-not (seq-some #'process-live-p watches)))
    ;; Turned on again, it follows the cube again.
    (borg-mode 1)
    (borg-test--until (and (string-match-p "borg:3" borg-mode-line)
                           (process-live-p (borg--cube-watch (car borg--cubes)))))))

(ert-deftest borg-test-what-an-item-says-is-shown-as-markdown ()
  (skip-unless (and (fboundp 'markdown-ts-view-mode)
                    (treesit-ready-p '(markdown markdown-inline) t)))
  (cl-letf (((symbol-function 'markdown-ts-appear-mode) nil))
    (borg-test--with-borg
      (borg-test--inbox
       (borg-test--item 15 "question" "Postgres or SQLite?" '(directive . "d1")
                        '(body . "I recommend **Postgres**:\n\n```sql\nSELECT 1;\n```\n")))
      (borg-inbox)
      (borg-test--until (= (borg--waiting) 1))
      (with-current-buffer "*borg-inbox*"
        (borg-test--goto "15 question")
        (magit-section-show (magit-current-section))
        ;; The buffer holds the words as the drone wrote them.
        (search-forward "I recommend **Postgres**:")
        (search-backward "Postgres")
        (should (memq 'markdown-ts-bold (ensure-list (get-text-property (point) 'font-lock-face))))
        (should (invisible-p (1- (point))))
        ;; The line of a fence is hidden with its indentation and its end,
        ;; and the code is not.
        (search-forward "```sql")
        (should (string-prefix-p "      ```sql" (buffer-substring (pos-bol) (pos-eol))))
        (should (invisible-p (pos-bol)))
        (should (invisible-p (pos-eol)))
        (search-forward "SELECT")
        (should-not (invisible-p (pos-bol)))
        (should-not (invisible-p (point)))
        ;; The code has the background of its block from its first character.
        (should (memq 'markdown-ts-code-block-markup-hidden
                      (ensure-list (get-text-property (match-beginning 0) 'font-lock-face))))))))

(ert-deftest borg-test-a-code-block-whose-mode-fails-is-shown-without-its-colours ()
  (skip-unless (and (fboundp 'markdown-ts-view-mode)
                    (treesit-ready-p '(markdown markdown-inline) t)))
  (require 'markdown-ts-mode)
  (defvar markdown-ts-code-block-modes)
  (cl-letf* ((asked nil)
             ((symbol-function 'markdown-ts-appear-mode) nil)
             ((symbol-function 'borg-test-broken-mode)
              (lambda () (setq asked t) (error "No such language")))
             (markdown-ts-code-block-modes markdown-ts-code-block-modes))
    (let ((shown (borg--fontify-markdown "**Postgres**:\n\n```borg-test-broken\nSELECT 1;\n```\n")))
      (should asked)
      (should (equal (get-text-property (string-search "Postgres" shown) 'font-lock-face shown)
                     '(markdown-ts-bold)))
      (should (equal (get-text-property (string-search "SELECT" shown) 'font-lock-face shown)
                     '(markdown-ts-code-block-markup-hidden))))))

(ert-deftest borg-test-a-table-is-drawn-to-fit-the-window ()
  (skip-unless (and (borg--markdown-p 'markdown-ts-view-mode)
                    (require 'markdown-ts-appear nil t)))
  (borg-test--with-borg
    (borg-test--inbox
     (borg-test--item 15 "question" "Postgres or SQLite?" '(directive . "d1")
                      '(body . "| Base | Use |\n|---|--:|\n| **Postgres** | many writers at once |\n| SQLite | one |\n")))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (with-current-buffer "*borg-inbox*"
      (borg-test--goto "15 question")
      (cl-letf (((symbol-function 'window-max-chars-per-line) (lambda (&rest _) 33)))
        (magit-section-show (magit-current-section)))
      (should (string-search (concat "      │ Base     │          Use │\n"
                                     "      ├──────────┼──────────────┤\n"
                                     "      │ Postgres │ many writers │\n"
                                     "      │          │      at once │\n"
                                     "      │ SQLite   │          one │\n")
                             (buffer-substring-no-properties (point-min) (point-max))))
      (search-forward "Postgres │")
      (should (memq 'bold (flatten-tree (get-text-property (match-beginning 0) 'font-lock-face)))))))

(ert-deftest borg-test-the-border-of-a-code-block-is-beside-each-of-its-lines ()
  (skip-unless (and (borg--markdown-p 'markdown-ts-view-mode)
                    (require 'markdown-ts-appear nil t)))
  (with-temp-buffer
    (borg--insert-text (borg--fontify-markdown "Words\n\n```\none\n\ntwo\n```\n"))
    (should (equal (buffer-substring-no-properties (point-min) (point-max))
                   "      Words\n\n      ```\n      one\n      \n      two\n      ```\n"))
    (should (equal (mapcar (lambda (line)
                             (goto-char (point-min))
                             (forward-line (1- line))
                             (get-text-property (point) 'display))
                           '(1 4 5 6))
                   '(nil "      │ " "      │ " "      │ ")))))

(ert-deftest borg-test-the-border-of-a-quote-is-beside-its-wrapped-lines ()
  (skip-unless (and (borg--markdown-p 'markdown-ts-view-mode)
                    (require 'markdown-ts-appear nil t)))
  (borg-test--with-borg
    (borg-test--inbox
     (borg-test--item 15 "question" "Postgres or SQLite?" '(directive . "d1")
                      '(body . "One.\n\n> Two.\n>\n> ```\n> Three.\n> ```\n\nFour.\n"))
     (borg-test--item 16 "question" "Tabs or spaces?" '(directive . "d1")))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 2))
    (with-current-buffer "*borg-inbox*"
      (cl-flet ((prefix (text)
                  (save-excursion
                    (goto-char (point-min))
                    (search-forward text)
                    (substring-no-properties (get-char-property (1- (point)) 'wrap-prefix)))))
        (borg-test--goto "15 question")
        (magit-section-show (magit-current-section))
        ;; With the bar of the item at point, and without it.
        (magit-section-update-highlight t)
        (should (equal (mapcar #'prefix '("One." "Two." "Three." "Four."))
                       '("       " "       ▎ " "       ▎ │ " "       ")))
        (borg-test--goto "16 question")
        (magit-section-update-highlight t)
        (should (equal (mapcar #'prefix '("One." "Two." "Three." "Four."))
                       '("      " "      ▎ " "      ▎ │ " "      ")))))))

(ert-deftest borg-test-lines-without-a-border-are-one-run-for-the-bar ()
  (with-temp-buffer
    (borg--insert-text "One.")
    (borg--insert-text "Two.\n\nThree.")
    (should (equal (get-text-property (point-min) 'wrap-prefix) "      "))
    (should-not (next-single-property-change (point-min) 'wrap-prefix))))

(ert-deftest borg-test-markdown-is-shown-where-its-tables-cannot-be-drawn ()
  (skip-unless (borg--markdown-p 'markdown-ts-view-mode))
  (cl-letf (((symbol-function 'markdown-ts-appear-mode) #'ignore)
            ((symbol-function 'borg--markdown-appear) (lambda (_) (error "No such function"))))
    (let* ((debug-on-error nil)
           (inhibit-message t)
           (shown (borg--fontify-markdown "**Postgres**\n\n| a | b |\n|---|---|\n")))
      (should (string-search "| a | b |" shown))
      (should (equal (get-text-property 2 'font-lock-face shown) '(markdown-ts-bold))))))

(ert-deftest borg-test-markdown-is-shown-as-written-without-its-grammars ()
  (cl-letf (((symbol-function 'treesit-ready-p) #'ignore))
    (should (equal-including-properties (borg--fontify-markdown "**Postgres**") "**Postgres**"))))

(ert-deftest borg-test-markdown-is-shown-as-written-where-its-mode-fails ()
  (cl-letf (((symbol-function 'treesit-ready-p) #'always)
            ((symbol-function 'markdown-ts-view-mode) (lambda () (error "No parser"))))
    (let ((debug-on-error nil)
          (inhibit-message t))
      (should (equal-including-properties (borg--fontify-markdown "**Postgres**") "**Postgres**")))))

(ert-deftest borg-test-the-item-at-point-has-a-bar-beside-what-it-says ()
  (borg-test--with-borg
    (borg-test--inbox
     (borg-test--item 15 "question" "Postgres or SQLite?" '(directive . "d1")
                      '(body . "I recommend Postgres."))
     (borg-test--item 16 "question" "Tabs or spaces?" '(directive . "d1")))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 2))
    (with-current-buffer "*borg-inbox*"
      (cl-flet ((highlighted (text)
                  (save-excursion
                    (borg-test--goto text)
                    (seq-some (lambda (overlay)
                                (eq (overlay-get overlay 'font-lock-face) 'magit-section-highlight))
                              (overlays-at (point)))))
                (barred (where)
                  (save-excursion
                    (if (stringp where) (borg-test--goto where) (goto-char where))
                    (pcase (and-let* ((prefix (get-char-property (point) 'line-prefix)))
                             (get-text-property 0 'display prefix))
                      (`((when ,shown left-fringe borg-item-bar borg-item-bar) . ,_)
                       (eval shown t))))))
        (borg-test--goto "15 question")
        (magit-section-show (magit-current-section))
        (magit-section-update-highlight t)
        (should (highlighted "15 question"))
        (should-not (barred "15 question"))
        (should (barred "I recommend Postgres"))
        (should-not (highlighted "I recommend Postgres"))
        ;; Closed, the line after its heading, which starts where its body
        ;; does, has no bar.  Opened again, the body has it again.
        (let ((section (magit-current-section)))
          (magit-section-hide section)
          (should-not (barred (oref section content)))
          (magit-section-show section)
          (should (barred "I recommend Postgres")))
        ;; From the heading of its directive, too.
        (borg-test--goto "  d1")
        (magit-section-update-highlight t)
        (should (highlighted "15 question"))
        (should (highlighted "16 question"))
        (should (barred "I recommend Postgres"))
        (should-not (highlighted "I recommend Postgres"))
        ;; Another item takes it.
        (borg-test--goto "16 question")
        (magit-section-update-highlight t)
        (should-not (highlighted "15 question"))
        (should-not (barred "I recommend Postgres"))))))

(ert-deftest borg-test-an-approval-opens-to-what-it-would-do ()
  (borg-test--with-borg
    (borg-test--approval)
    (borg-test--write "answer.out" "Accepted and done. Committed: abc1234 on main.")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (with-current-buffer "*borg-inbox*"
      (borg-test--goto "12 approval")
      ;; It is not accepted before it has shown what it would do.
      (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Asked too early"))))
        (borg-accept)
        (borg-accept))
      (borg-test--until (string-match-p "^ +\\+two$" (buffer-string)))
      (should-not (borg-test--calls "answer"))
      (search-forward "+two")
      (should (eq (get-text-property (match-beginning 0) 'font-lock-face) 'diff-added))
      (search-backward "-one")
      (should (eq (get-text-property (point) 'font-lock-face) 'diff-removed))
      (should (equal (alist-get 'id (cdr (borg--at 'borg-item-section))) 12))
      ;; The draft is read once, however often the buffer is drawn.
      (borg--changed)
      (should (= 1 (length (borg-test--calls "inbox 12"))))

      (save-window-excursion
        (borg-show-draft)
        (should (eq (window-buffer) (get-buffer "*borg-draft*")))
        (with-current-buffer "*borg-draft*"
          (should (eq major-mode 'diff-mode))
          (should buffer-read-only)
          (should (equal (buffer-string) borg-test--draft))))

      ;; Closed again, it is opened and not accepted.
      (borg-test--goto "12 approval")
      (magit-section-hide (magit-current-section))
      (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Asked while closed"))))
        (borg-accept))
      (should (string-match-p "^ +\\+two$" (buffer-string)))

      (cl-letf (((symbol-function 'y-or-n-p) #'ignore))
        (borg-accept))
      (should-not (borg-test--calls "answer"))
      ;; The accept names the draft that was shown.
      (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) t)))
        (borg-accept))
      (borg-test--until (borg-test--calls "answer"))
      (should (equal (borg-test--calls "answer") '("answer 12 accept --seen=seal-1 --cube work"))))))

(defun borg-test--headings (class)
  "Return the first lines of the sections of CLASS in the current buffer."
  (let (lines)
    (magit-map-sections
     (lambda (section)
       (when (cl-typep section class)
         (push (save-excursion
                 (goto-char (oref section start))
                 (string-trim (buffer-substring-no-properties (pos-bol) (pos-eol))))
               lines))))
    (nreverse lines)))

(defconst borg-test--large-draft
  (concat "Merge the branch b into main, in /src/app.\n\nIts commits:\n\n"
          "    abc1234 Add the list\n    def5678 Move a file\n\n"
          "What changes in main:\n\n"
          "diff --git a/list.txt b/list.txt\nnew file mode 100644\nindex 0000000..1111111\n"
          "--- /dev/null\n+++ b/list.txt\n@@ -0,0 +1,120 @@\n"
          (mapconcat (lambda (n) (format "+line %d\n" n)) (number-sequence 1 120))
          "diff --git a/main.txt b/main.txt\nindex 1111111..2222222 100644\n"
          "--- a/main.txt\n+++ b/main.txt\n@@ -1,2 +1,2 @@\n-one\n+two\n same\n"
          "@@ -9 +9 @@ here\n--- dashes\n+++ pluses\n"
          "diff --git a/old name.txt b/new name.txt\nsimilarity index 100%\n"
          "rename from old name.txt\nrename to new name.txt\n"
          "diff --git \"a/\\303\\274ber.png\" \"b/\\303\\274ber.png\"\ndeleted file mode 100644\n"
          "index 3333333..0000000\n"
          "Binary files \"a/\\303\\274ber.png\" and /dev/null differ\n")
  "A draft with two commits, and a diff of more than `borg--small-diff' lines.")

(ert-deftest borg-test-a-large-diff-opens-to-its-files ()
  (borg-test--with-borg
    (borg-test--approval borg-test--large-draft)
    (borg-test--write "answer.out" "Done.")
    (borg-test--open-approval)
    (should (equal (borg-test--headings 'borg-commit-section)
                   '("abc1234 Add the list" "def5678 Move a file")))
    (should (string-match-p "^ +4 files  \\+122 -2$" (buffer-string)))
    (should (equal (borg-test--headings 'borg-file-section)
                   '("new file   list.txt  +120"
                     "modified   main.txt  +2 -2"
                     "renamed    old name.txt -> new name.txt"
                     "deleted    über.png")))
    (should-not (string-match-p "line 1\\|two" (buffer-string)))

    ;; A file that is opened stays so when the buffer is drawn again, and
    ;; point stays where it is in it.
    (borg-test--goto "modified   main.txt")
    (magit-section-toggle (magit-current-section))
    (should (equal (borg-test--headings 'borg-hunk-section)
                   '("@@ -1,2 +1,2 @@" "@@ -9 +9 @@ here")))
    (search-forward "+++ pluses")
    (borg--changed)
    (should (looking-back "\\+\\+\\+ pluses" (pos-bol)))
    (should (eq (get-text-property (1- (point)) 'font-lock-face) 'diff-added))
    (should-not (string-match-p "line 1" (buffer-string)))
    ;; Closed with its item, it is open when the item is opened again.
    (borg-test--goto "12 approval")
    (magit-section-hide (magit-current-section))
    (borg--changed)
    (should-not (borg-test--headings 'borg-file-section))
    (magit-section-show (magit-current-section))
    (should (= 2 (length (borg-test--headings 'borg-hunk-section))))

    ;; A line of the diff belongs to the item, whose bar is shown there.
    (search-forward "+two")
    (magit-section-update-highlight t)
    (should (equal (alist-get 'id (cdr (borg--at 'borg-item-section))) 12))
    (should (seq-some (lambda (overlay) (overlay-get overlay 'line-prefix))
                      (overlays-at (point))))
    ;; Its files need not be open for a step to be accepted.
    (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) t)))
      (borg-accept))
    (borg-test--until (borg-test--calls "answer"))
    (should (equal (borg-test--calls "answer") '("answer 12 accept --seen=seal-1 --cube work")))))

(ert-deftest borg-test-the-line-of-a-file-says-what-became-of-it ()
  (pcase-dolist (`(,header . ,heading)
                 '(("diff --git a/m.sh b/m.sh\nold mode 100644\nnew mode 100755\n"
                    . "modified   m.sh  mode 100644 -> 100755")
                   ("diff --git a/n.sh b/n.sh\nnew file mode 100755\nindex 0000000..1111111\n"
                    . "new file   n.sh  mode 100755")
                   ("diff --git a/n.txt b/n.txt\nnew file mode 100644\nindex 0000000..1111111\n"
                    . "new file   n.txt")
                   ("diff --git a/a b/c b/a b/c\nindex 1111111..2222222 100644\n--- a/a b/c\n+++ b/a b/c\n"
                    . "modified   a b/c")
                   ("diff --git a/a.sh b/b.sh\nold mode 100755\nnew mode 100644\nsimilarity index 90%\nrename from a.sh\nrename to b.sh\n"
                    . "renamed    a.sh -> b.sh  mode 100755 -> 100644")))
    (should (equal (borg--diff-heading header) heading))))

(ert-deftest borg-test-point-stays-in-the-item-whose-draft-is-read-again ()
  (borg-test--with-borg
    (borg-test--approval)
    (borg-test--inbox
     (borg-test--item 12 "approval" "commit on main: Fix it" '(directive . "d1") '(drone . "drone-1"))
     (borg-test--item 13 "approval" "commit on main: Another" '(directive . "d1") '(drone . "drone-1")))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 2))
    (set-buffer "*borg-inbox*")
    (borg-test--goto "12 approval")
    (magit-section-show (magit-current-section))
    (borg-test--until (eq (car (borg--draft (car borg--cubes) 12)) 'draft))
    (goto-char (point-min))
    (search-forward "+two")
    (borg--drop-draft (car borg--cubes) 12)
    (borg--render (current-buffer))
    (should (eq (car (borg--draft (car borg--cubes) 12)) 'reading))
    (beginning-of-line)
    (should (looking-at-p " +12 approval"))
    (borg-test--until (eq (car (borg--draft (car borg--cubes) 12)) 'draft))
    (should (looking-at-p " +12 approval"))

    ;; A region that ends in the draft still touches the item.
    (search-forward "+two")
    (set-mark (point-min))
    (borg--drop-draft (car borg--cubes) 12)
    (borg--render (current-buffer))
    (should (equal (mapcar (lambda (section) (alist-get 'id (cdr (oref section value))))
                           (borg--approvals-in-region))
                   '(12)))))

(ert-deftest borg-test-a-draft-is-shown-that-was-not-read-yet ()
  (borg-test--with-borg
    (borg-test--approval)
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (set-buffer "*borg-inbox*")
    (borg-test--goto "12 approval")
    (should-not (borg--draft (car borg--cubes) 12))
    (save-window-excursion
      (borg-show-draft)
      (borg-test--until (get-buffer "*borg-draft*"))
      (with-current-buffer "*borg-draft*"
        (should (equal (buffer-string) borg-test--draft))))))

(defvar-keymap borg-test-item-map "a" #'borg-accept)

(defclass borg-test-item-section (borg-item-section)
  ((keymap :initform 'borg-test-item-map)))

(ert-deftest borg-test-the-keys-of-an-item-work-in-its-draft ()
  (borg-test--with-borg
    (borg-test--approval borg-test--large-draft)
    (borg-test--open-approval)
    (let* ((cube (car borg--cubes))
           (item (car (borg--cube-items cube))))
      (with-temp-buffer
        (magit-section-mode)
        (let ((inhibit-read-only t))
          (magit-insert-section (magit-section)
            (magit-insert-section (borg-test-item-section (cons cube item))
              (magit-insert-heading "An item")
              (borg-insert-item-body cube item))
            (insert "Not of an item\n")))
        (borg-test--goto "modified   main.txt")
        (magit-section-show (magit-current-section))
        (dolist (text '("An item" "Merge the branch" "abc1234 Add the list"
                        "new file   list.txt" "modified   main.txt" "@@ -1,2 +1,2 @@" "+two"))
          (goto-char (point-min))
          (search-forward text)
          (backward-char)
          (ert-info (text :prefix "At: ")
            (should (eq (key-binding "a") #'borg-accept))))
        (borg-test--goto "Not of an item")
        (should-not (eq (key-binding "a") #'borg-accept))))))

(ert-deftest borg-test-a-step-outside-of-git-is-shown-in-full ()
  (borg-test--with-borg
    (borg-test--approval (concat "Run this command line as you, in /src/app:\n\n    git apply <<EOF\n"
                                 (substring borg-test--large-draft
                                            (string-search "diff --git" borg-test--large-draft))
                                 "EOF\n")
                         nil '(body . "It applies the patch."))
    (borg-test--open-approval)
    (should-not (borg-test--headings 'borg-file-section))
    (should (string-match-p "^ +\\+line 120$" (buffer-string)))
    (should (string-match-p "^ +EOF$" (buffer-string)))))

(defmacro borg-test--with-repo (&rest body)
  "Run BODY with a git repository of two commits in `repo'.
The second changes one.txt and adds two.txt.  Its hash is in `tip'."
  (declare (indent 0))
  `(with-environment-variables (("GIT_CONFIG_GLOBAL" "/dev/null") ("GIT_CONFIG_SYSTEM" "/dev/null"))
     (let* ((repo (file-name-as-directory (file-truename (make-temp-file "borg-test-repo" t))))
            (default-directory repo)
            tip)
       (unwind-protect
           (save-window-excursion
             (cl-flet ((git (&rest args)
                         (with-temp-buffer
                           (let ((status (apply #'call-process "git" nil t nil
                                                "-c" "user.name=T" "-c" "user.email=t@example.com" args)))
                             (unless (eq status 0)
                               (error "Git: %s" (buffer-string))))
                           (string-trim (buffer-string)))))
               (git "init" "-q" "-b" "main")
               (write-region "one\n" nil "one.txt" nil 'silent)
               (git "add" ".")
               (git "commit" "-q" "-m" "First")
               (git "checkout" "-q" "-b" "b")
               (write-region "1\n" nil "one.txt" nil 'silent)
               (write-region "2\n" nil "two.txt" nil 'silent)
               (git "add" ".")
               (git "commit" "-q" "-m" "Second")
               (setq tip (git "rev-parse" "HEAD"))
               (git "checkout" "-q" "main")
               ,@body))
         (dolist (buffer (buffer-list))
           (when (provided-mode-derived-p (buffer-local-value 'major-mode buffer) 'magit-mode)
             (kill-buffer buffer)))
         (delete-directory repo t)))))

(ert-deftest borg-test-magit-shows-what-would-land ()
  (borg-test--with-repo
    (borg-test--with-borg
      (borg-test--approval
       (format "Merge the branch b into main, in %s.\n\nIts commits:\n\n    %s Second\n\nWhat changes in main:\n\n%s\n"
               repo (substring tip 0 7)
               (git "diff" "--src-prefix=a/" "--dst-prefix=b/" (concat "HEAD..." tip)))
       nil `(repo . ,repo) `(range . ,(concat "HEAD..." tip)))
      (borg-test--open-approval)
      (borg-test--goto "new file   two.txt")
      (borg-visit)
      (with-current-buffer (window-buffer)
        (should (eq major-mode 'magit-diff-mode))
        (should (equal default-directory repo))
        (should (looking-at-p "new file +two\\.txt"))
        (should (string-match-p "^\\+2$" (buffer-string))))

      (switch-to-buffer "*borg-inbox*")
      (borg-test--goto "Second")
      (borg-visit)
      (with-current-buffer (window-buffer)
        (should (eq major-mode 'magit-revision-mode))
        (should (string-match-p tip (buffer-string))))

      ;; Elsewhere in the item it is the drone's terminal that is shown.
      (switch-to-buffer "*borg-inbox*")
      (borg-test--goto "Merge the branch")
      (borg-visit)
      (should (equal shown '(("session:1" "block:1" nil)))))))

(ert-deftest borg-test-magit-shows-the-tree-of-files-to-commit ()
  (borg-test--with-repo
    (borg-test--with-borg
      (write-region "new\n" nil "new.txt" nil 'silent)
      (borg-test--approval
       "Commit these files on main:\n\n    new.txt\n\ndiff --git a/new.txt b/new.txt\nnew file mode 100644\nindex 0000000..3e75765\n--- /dev/null\n+++ b/new.txt\n@@ -0,0 +1 @@\n+new\n"
       nil `(repo . ,repo))
      (borg-test--open-approval)
      ;; A file that git does not track yet is in the status alone.
      (borg-test--goto "new file   new.txt")
      (borg-show-draft)
      (with-current-buffer (window-buffer)
        (should (eq major-mode 'magit-status-mode))
        (should (looking-at-p "new\\.txt"))
        (ert-with-message-capture said
          (borg--goto-file "elsewhere.txt")
          (should (string-match-p "magit does not list elsewhere\\.txt" said))
          (should (looking-at-p "new\\.txt"))))

      ;; A file that has changed is open there.
      (write-region "changed\n" nil "one.txt" nil 'silent)
      (borg-test--approval
       (concat "Commit these files on main:\n\n    one.txt\n\n"
               (git "diff" "--src-prefix=a/" "--dst-prefix=b/" "HEAD") "\n")
       "seal-2" `(repo . ,repo))
      (borg-test--event "inbox.changed" "12")
      (switch-to-buffer "*borg-inbox*")
      (borg-test--until (equal (nth 2 (borg--draft (car borg--cubes) 12)) "seal-2"))
      (borg-test--goto "modified   one.txt")
      (borg-visit)
      (with-current-buffer (window-buffer)
        (should (eq major-mode 'magit-status-mode))
        (should (looking-at-p "modified +one\\.txt\n@@ .*\n-one\n\\+changed"))
        (should-not (invisible-p (pos-bol 2)))
        (magit-section-hide (magit-get-section '((unstaged) (status)))))
      (switch-to-buffer "*borg-inbox*")
      (borg-visit)
      (with-current-buffer (window-buffer)
        (should (looking-at-p "modified +one\\.txt"))
        (should-not (invisible-p (point)))
        (should-not (invisible-p (pos-bol 2)))))))

(ert-deftest borg-test-a-step-on-another-machine-is-shown-as-borg-printed-it ()
  (borg-test--with-repo
    (borg-test--with-borg
      (borg-test--approval borg-test--large-draft nil
                           `(repo . ,repo) '(host . "far") '(range . "HEAD...def5678"))
      (borg-test--open-approval)
      (borg-test--goto "Move a file")
      (should-error (borg-visit) :type 'user-error)
      (borg-test--goto "modified   main.txt")
      (borg-visit)
      (with-current-buffer (window-buffer)
        (should (equal (buffer-name) "*borg-draft*"))
        (should (equal (buffer-string) borg-test--large-draft))
        (should (looking-at-p "diff --git a/main\\.txt")))
      ;; Git writes this name in another way.
      (switch-to-buffer "*borg-inbox*")
      (borg-test--goto "deleted    über.png")
      (ert-with-message-capture said
        (borg-visit)
        (should (string-match-p "über\\.png is not found" said)))
      (with-current-buffer (window-buffer)
        (should (bobp))
        (borg--show-draft (borg--draft (car borg--cubes) 12) nil "MAIN.txt")
        (should (bobp))))))

(defun borg-test--steps (&rest items)
  "Put ITEMS in the inbox of the cube work.
In full each carries a draft and a seal that name its ID."
  (apply #'borg-test--inbox items)
  (dolist (item items)
    (let-alist item
      (borg-test--write (format "item-%d.json" .id)
                        `((cube . "work")
                          (items . [(,@item (draft . ,(format "Create the area %d.\n" .id))
                                            (seal . ,(format "seal-%d" .id)))]))))))

(ert-deftest borg-test-the-steps-in-a-region-are-accepted-together ()
  (borg-test--with-borg
    (let ((transient-mark-mode t))
      (borg-test--steps
       (borg-test--item 12 "approval" "area alpha: The API" '(directive . "d1") '(drone . "drone-1"))
       (borg-test--item 13 "question" "Which port?" '(directive . "d1") '(drone . "drone-1"))
       (borg-test--item 14 "approval" "area beta: The client" '(directive . "d1") '(drone . "drone-1"))
       (borg-test--item 15 "approval" "area gamma: The docs" '(directive . "d1") '(drone . "drone-1")))
      (borg-test--write "answer.out" "Done.")
      (borg-inbox)
      (borg-test--until (= (borg--waiting) 4))
      (with-current-buffer "*borg-inbox*"
        ;; The region touches the first three items.
        (borg-test--goto "12 approval")
        (set-mark (point))
        (borg-test--goto "15 approval")
        (activate-mark)
        (should (use-region-p))
        ;; They are opened first, and not accepted.
        (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Asked too early"))))
          (borg-accept)
          (borg-accept))
        (borg-test--until (string-match-p "Create the area 14" (buffer-string)))
        (borg-test--until (string-match-p "Create the area 12" (buffer-string)))
        (should-not (string-match-p "Create the area 15" (buffer-string)))
        (should-not (borg-test--calls "answer"))
        ;; The region is as it was, in the buffer that was drawn again.
        (should (use-region-p))
        (should (= (region-beginning) (save-excursion (borg-test--goto "12 approval") (point))))
        (should (= (region-end) (save-excursion (borg-test--goto "15 approval") (point))))
        ;; One question, and each is accepted as the draft that was shown.
        (let (asked)
          (cl-letf (((symbol-function 'y-or-n-p) (lambda (prompt) (push prompt asked) t)))
            (borg-accept))
          (should (equal asked '("  12 area alpha: The API\n  14 area beta: The client\nAccept these 2 steps? "))))
        (borg-test--until (= (length (borg-test--calls "answer")) 2))
        (should (equal (sort (borg-test--calls "answer") #'string<)
                       '("answer 12 accept --seen=seal-12 --cube work"
                         "answer 14 accept --seen=seal-14 --cube work")))
        (should-not (use-region-p))
        ;; A region without a step to approve accepts nothing.
        (borg-test--goto "13 question")
        (set-mark (point))
        (forward-line 1)
        (activate-mark)
        (should-error (borg-accept) :type 'user-error)))))

(ert-deftest borg-test-a-region-keeps-its-steps-when-they-open ()
  (borg-test--with-borg
    (borg-test--steps
     (borg-test--item 12 "approval" "area alpha: The API" '(directive . "d1"))
     (borg-test--item 13 "approval" "area beta: The client" '(directive . "d1"))
     (borg-test--item 16 "approval" "area gamma: The docs" '(directive . "d3"))
     (borg-test--item 17 "approval" "area delta: The tests" '(directive . "d3")))
    (borg-test--write "answer.out" "Done.")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 4))
    (with-current-buffer "*borg-inbox*"
      (dolist (item '("12 approval" "13 approval"))
        (borg-test--goto item)
        (magit-section-show (magit-current-section)))
      (borg-test--until (not (borg-test--calling)))
      (let ((transient-mark-mode t)
            asked)
        ;; From the first item of d3 to the empty line under its last one.
        (borg-test--goto "16 approval")
        (push-mark (point) t t)
        (borg-test--goto "17 approval")
        (forward-line 1)
        (should (looking-at-p "$"))
        (cl-letf (((symbol-function 'y-or-n-p) (lambda (prompt) (push prompt asked) t)))
          (borg-accept)
          (borg-test--until (not (borg-test--calling)))
          (should-not asked)
          (borg-accept))
        (borg-test--until (= (length (borg-test--calls "answer")) 2))
        (should (equal asked '("  16 area gamma: The docs\n  17 area delta: The tests\nAccept these 2 steps? ")))
        (should (equal (sort (borg-test--calls "answer") #'string<)
                       '("answer 16 accept --seen=seal-16 --cube work"
                         "answer 17 accept --seen=seal-17 --cube work")))))))

(ert-deftest borg-test-a-region-does-not-come-to-touch-other-steps ()
  (borg-test--with-borg
    (borg-test--steps
     (borg-test--item 12 "approval" "area alpha: The API" '(directive . "d1"))
     (borg-test--item 13 "approval" "area beta: The client" '(directive . "d1"))
     (borg-test--item 14 "approval" "area gamma: The docs" '(directive . "d1")))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 3))
    (with-current-buffer "*borg-inbox*"
      (let ((transient-mark-mode t)
            (cube (car borg--cubes)))
        (dolist (item '("12 approval" "13 approval" "14 approval"))
          (borg-test--goto item)
          (magit-section-show (magit-current-section)))
        (borg-test--until (not (borg-test--calling)))

        ;; From the error of the cube, which goes away.
        (setf (borg--cube-error cube) "borg did not answer")
        (borg--render (current-buffer))
        (borg-test--goto "      borg did not answer")
        (push-mark (point) t t)
        (borg-test--goto "12 approval")
        (end-of-line)
        (borg--render (current-buffer))
        (should (use-region-p))
        (should (= 1 (length (borg--approvals-in-region))))
        (setf (borg--cube-error cube) nil)
        (borg--render (current-buffer))
        (should-not (use-region-p))

        ;; Into an item that is answered.
        (borg-test--goto "12 approval")
        (push-mark (point) t t)
        (borg-test--goto "13 approval")
        (forward-line 2)
        (borg--render (current-buffer))
        (should (= 2 (length (borg--approvals-in-region))))
        (setf (borg--cube-items cube)
              (seq-remove (lambda (item) (= (alist-get 'id item) 13)) (borg--cube-items cube)))
        (borg--render (current-buffer))
        (should-not (use-region-p))))))

(ert-deftest borg-test-the-empty-line-under-a-cube-accepts-nothing ()
  (borg-test--with-borg
    (borg-test--steps
     (borg-test--item 12 "approval" "area alpha: The API" '(directive . "d1"))
     (borg-test--item 13 "approval" "area beta: The client" '(directive . "d1")))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 2))
    (with-current-buffer "*borg-inbox*"
      (borg-test--goto "13 approval")
      (forward-line 1)
      (should (looking-at-p "$"))
      (should (cl-typep (magit-current-section) 'borg-cube-section))
      (should-error (borg-accept) :type 'user-error)
      (should-not (borg-test--calls "inbox 12")))))

(ert-deftest borg-test-the-question-names-the-cube-of-a-step ()
  (borg-test--with-borg
    (borg-test--write "cubes.json" '((cubes . [((name . "work") (home . "/cubes/work"))
                                                    ((name . "play") (home . "/cubes/play"))])))
    (borg-test--write "ls-play.json" '((cube . "play") (directives . []) (areas . [])))
    (borg-test--write "events-play" "")
    (borg-test--steps (borg-test--item 12 "approval" "area alpha: The API" '(directive . "d1")))
    (borg-test--write "inbox-play.json"
                      `((cube . "play")
                        (items . [,(borg-test--item 12 "approval" "area beta: The client"
                                                    '(directive . "d2"))])))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 2))
    (with-current-buffer "*borg-inbox*"
      (borg-accept-all)
      (borg-test--until (not (borg-test--calling)))
      (let (asked)
        (cl-letf (((symbol-function 'y-or-n-p)
                   (lambda (prompt)
                     (push prompt asked)
                     ;; All of a long list shows.
                     (should (equal max-mini-window-height 1.0))
                     nil)))
          (borg-accept-all))
        (should (equal asked '("  work 12 area alpha: The API\n  play 12 area beta: The client\nAccept these 2 steps? ")))))))

(ert-deftest borg-test-a-region-may-start-in-the-first-lines ()
  (borg-test--with-borg
    (borg-test--steps
     (borg-test--item 12 "approval" "area alpha: The API" '(directive . "d1")))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (with-current-buffer "*borg-inbox*"
      (let ((transient-mark-mode t))
        (dolist (line '(1 2))
          (goto-char (point-min))
          (forward-line (1- line))
          (push-mark (point) t t)
          (borg-test--goto "12 approval")
          (end-of-line)
          (magit-section-update-highlight t)
          (borg--render (current-buffer))
          (should (use-region-p))
          (should (= 1 (length (borg--approvals-in-region)))))))))

(ert-deftest borg-test-the-steps-under-a-heading-are-accepted-together ()
  (borg-test--with-borg
    (borg-test--steps
     (borg-test--item 12 "approval" "area alpha: The API" '(directive . "d1"))
     (borg-test--item 13 "question" "Which port?" '(directive . "d1"))
     (borg-test--item 14 "approval" "area beta: The client" '(directive . "d1"))
     (borg-test--item 16 "approval" "area delta: The tests" '(directive . "d3"))
     (borg-test--item 17 "approval" "area epsilon: The site" '(directive . "d3"))
     (borg-test--item 18 "question" "Which host?" '(directive . "d0")))
    (borg-test--write "answer.out" "Done.")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 6))
    (with-current-buffer "*borg-inbox*"
      (cl-flet ((opens (command)
                  (cl-letf (((symbol-function 'y-or-n-p)
                             (lambda (&rest _) (error "Asked too early"))))
                    (funcall command)))
                (asks (command)
                  (let (asked)
                    (cl-letf (((symbol-function 'y-or-n-p)
                               (lambda (prompt) (push prompt asked) t)))
                      (funcall command))
                    asked)))
        ;; On the heading of a directive, its steps are opened first.
        (borg-test--goto "  d1")
        (opens #'borg-accept)
        (opens #'borg-accept)
        (borg-test--until (string-match-p "Create the area 12" (buffer-string)))
        (borg-test--until (string-match-p "Create the area 14" (buffer-string)))
        (should-not (string-match-p "Create the area 16" (buffer-string)))
        (should (looking-at-p "  d1$"))
        ;; Steps under a closed heading are not shown, so it is opened.
        (magit-section-hide (magit-current-section))
        (opens #'borg-accept)
        (should-not (oref (magit-current-section) hidden))
        (should-not (borg-test--calls "answer"))
        (should (equal (asks #'borg-accept)
                       '("  12 area alpha: The API\n  14 area beta: The client\nAccept these 2 steps? ")))
        ;; Once the answers are taken, what the steps would do is read again.
        (borg-test--until (not (borg-test--calling)))
        (should (equal (sort (borg-test--calls "answer") #'string<)
                       '("answer 12 accept --seen=seal-12 --cube work"
                         "answer 14 accept --seen=seal-14 --cube work")))
        ;; A heading without a step to approve accepts nothing.
        (borg-test--goto "  d0")
        (should-error (borg-accept) :type 'user-error)

        ;; All steps of the inbox go the same way.
        (opens #'borg-accept-all)
        (borg-test--until (string-match-p "Create the area 16" (buffer-string)))
        (borg-test--until (string-match-p "Create the area 17" (buffer-string)))
        (should (looking-at-p "  d0$"))
        (should (string-suffix-p "\n  17 area epsilon: The site\nAccept these 4 steps? "
                                 (car (asks #'borg-accept-all))))
        (borg-test--until (= (length (borg-test--calls "answer")) 6))
        (should (member "answer 17 accept --seen=seal-17 --cube work"
                        (borg-test--calls "answer")))))))

(ert-deftest borg-test-a-draft-that-changes-is-not-accepted-unseen ()
  (borg-test--with-borg
    (borg-test--approval)
    (borg-test--write "answer.out" "Done.")
    (borg-test--open-approval)
    (let ((cube (car borg--cubes))
          (changed (concat borg-test--draft "+three\n")))
      ;; It changes while she is asked whether to accept it.
      (ert-with-message-capture said
        (cl-letf (((symbol-function 'y-or-n-p)
                   (lambda (&rest _)
                     (borg-test--approval changed "seal-2")
                     (borg-test--event "inbox.changed" "12")
                     (borg-test--until (equal (nth 2 (borg--draft cube 12)) "seal-2"))
                     t)))
          (borg-accept))
        (should (string-match-p "has changed" said)))
      (borg-test--until (not (borg-test--calling)))
      (should-not (borg-test--calls "answer"))
      ;; The buffer shows what it would do now, and that is what is accepted.
      (should (string-match-p "^ +\\+three$" (buffer-string)))
      (borg-test--goto "12 approval")
      (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) t)))
        (borg-accept))
      (borg-test--until (borg-test--calls "answer"))
      (should (equal (borg-test--calls "answer") '("answer 12 accept --seen=seal-2 --cube work")))

      ;; An answer that borg is still reading is dropped once the draft
      ;; has changed.
      (borg-test--until (not (borg-test--calling)))
      (borg--read-draft cube 12)
      (borg--drop-draft cube 12)
      (kill-buffer "*borg-inbox*")
      (borg-test--until (not (borg-test--calling)))
      (should-not (borg--draft cube 12)))))

(ert-deftest borg-test-a-draft-is-read-again-after-a-gap ()
  (borg-test--with-borg
    (borg-test--approval)
    (borg-test--open-approval)
    (let ((cube (car borg--cubes))
          (borg--watch-retry 0.1))
      ;; While no events are followed, what it would do may change.
      (borg-test--approval (concat borg-test--draft "+three\n") "seal-2")
      (let ((watch (borg--cube-watch cube)))
        (delete-process watch)
        (borg-test--until (and (process-live-p (borg--cube-watch cube))
                               (not (eq watch (borg--cube-watch cube))))))
      (borg-test--until (equal (nth 2 (borg--draft cube 12)) "seal-2"))
      (should (string-match-p "^ +\\+three$" (buffer-string))))))

(ert-deftest borg-test-a-draft-that-cannot-be-read-is-not-accepted ()
  (borg-test--with-borg
    (borg-test--approval)
    (borg-test--write "item-12.json"
                      `((cube . "work")
                        (items . ,(vector (borg-test--item 12 "approval" "commit on main: Fix it")))))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (with-current-buffer "*borg-inbox*"
      (let ((cube (car borg--cubes)))
        (borg-test--goto "12 approval")
        (magit-section-show (magit-current-section))
        (borg-test--until (eq (car (borg--draft cube 12)) 'failed))
        (should (string-match-p "borg did not say what this would do" (buffer-string)))
        ;; Accepting asks borg again, and accepts nothing.
        (borg-test--approval)
        (borg-test--goto "12 approval")
        (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Asked without a draft"))))
          (borg-accept))
        (borg-test--until (eq (car (borg--draft cube 12)) 'draft))
        (should (string-match-p "^ +\\+two$" (buffer-string)))
        (should-not (borg-test--calls "answer"))))))

(ert-deftest borg-test-a-program-that-has-ended-is-sent-nothing ()
  (borg-test--with-borg
    (let ((send-eof (symbol-function 'process-send-eof))
          said)
      ;; The program ends before the end of its input is sent.
      (cl-letf (((symbol-function 'process-send-eof)
                 (lambda (process)
                   (while (process-live-p process)
                     (accept-process-output process 0.02))
                   (funcall send-eof process))))
        (borg--call '("cube" "ls" "--json") (lambda (&rest result) (setq said result))))
      (borg-test--until said)
      (should (car said))
      (should (string-match-p "\"work\"" (cadr said))))))

(ert-deftest borg-test-words-go-by-standard-input ()
  (borg-test--with-borg
    (borg-test--inbox
     (borg-test--item 12 "approval" "push borg/d1 to origin" '(directive . "d1"))
     (borg-test--item 13 "question" "Which port?" '(directive . "d1"))
     (borg-test--item 14 "result" "Shipped." '(directive . "d1"))
     (borg-test--item 15 "stuck" "mail for drone-1 is stuck" '(directive . "d1"))
     (borg-test--item 16 "turn" "drone-1 waits for your words"
                      '(directive . "d1") '(drone . "drone-1")))
    (borg-test--write "answer.out" "Done.")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 5))
    (with-current-buffer "*borg-inbox*"
      (cl-flet ((says (words on command)
                  (save-window-excursion
                    (with-current-buffer "*borg-inbox*"
                      (borg-test--goto on)
                      (funcall command))
                    (with-current-buffer (window-buffer)
                      (should borg-words-mode)
                      (insert words)
                      (borg-words-send)
                      (let ((buffer (current-buffer)))
                        (borg-test--until (not (buffer-live-p buffer))))))))
        ;; Words that begin like a verdict are still words.
        (says "accept the first one" "13 question" #'borg-answer)
        (borg-test--until (member "answer 13 - --cube work" (borg-test--calls)))
        (should (equal (borg-test--input) "accept the first one"))

        (says "Not on a Friday." "12 approval" #'borg-refuse)
        (borg-test--until (member "answer 12 refuse - --cube work" (borg-test--calls)))
        (should (equal (borg-test--input) "Not on a Friday."))
        (says "  " "12 approval" #'borg-refuse)
        (borg-test--until (member "answer 12 refuse --cube work" (borg-test--calls)))
        ;; Words alone answer a step in place of an accept or a refusal.
        (says "The state lives in staging." "12 approval" #'borg-answer)
        (borg-test--until (member "answer 12 - --cube work" (borg-test--calls)))
        (should (equal (borg-test--input) "The state lives in staging."))
        (should-error (says "" "12 approval" #'borg-answer) :type 'user-error)

        (says "The tests are missing." "14 result" #'borg-refuse)
        (borg-test--until (member "answer 14 - --cube work" (borg-test--calls)))
        (should (equal (borg-test--input) "The tests are missing."))
        (should-error (says "" "14 result" #'borg-answer) :type 'user-error)

        ;; A drone that waits for your words gets them.
        (says "Go on with the second one." "16 turn" #'borg-answer)
        (borg-test--until (member "answer 16 - --cube work" (borg-test--calls)))
        (should (equal (borg-test--input) "Go on with the second one."))
        (should-error (says "" "16 turn" #'borg-answer) :type 'user-error)

        ;; Each kind takes its own answers.
        (dolist (words '("13 question" "16 turn"))
          (borg-test--goto words)
          (should-error (borg-accept) :type 'user-error)
          (should-error (borg-refuse) :type 'user-error))
        (borg-test--goto "15 stuck")
        (should-error (borg-answer) :type 'user-error)
        (should-error (borg-refuse) :type 'user-error)
        (borg-accept)
        (borg-test--until (member "answer 15 --cube work" (borg-test--calls)))
        (goto-char (point-min))
        (should-error (borg-accept) :type 'user-error)))))

(ert-deftest borg-test-words-are-kept-until-borg-takes-them ()
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 13 "question" "Which port?" '(directive . "d1")))
    (borg-test--write "answer.out" "Done.")
    (borg-test--write "fail-answer" "borg: item 13 is answered already\n")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (save-window-excursion
      (with-current-buffer "*borg-inbox*"
        (borg-test--goto "13 question")
        (borg-answer))
      (with-current-buffer (window-buffer)
        (should (equal (buffer-name) "*borg-answer: work 13*"))
        (should (equal header-line-format
                       " C-c C-c answers, C-c C-k cancels.  Your answer to: Which port?"))
        (insert "8080")
        (setq-local fill-column 33)
        ;; Where borg cannot be started.
        (let ((borg-program (expand-file-name "missing" borg-test--dir)))
          (ert-with-message-capture said
            (borg-words-send)
            (should (string-match-p "borg: item 13: " said))))
        (should-not borg--sending)
        (should-not buffer-read-only)
        ;; Where borg does not take them.
        (ert-with-message-capture said
          (borg-words-send)
          (should buffer-read-only)
          (should-error (insert "and 443") :type 'buffer-read-only)
          (should-error (borg-words-cancel) :type 'user-error)
          (borg-test--until (string-match-p "item 13 is answered already" said)))
        (should-not borg--sending)
        (should-not buffer-read-only)))
    ;; Shown again, the buffer holds the words and is not set up again.
    (delete-file (expand-file-name "fail-answer" borg-test--dir))
    (save-window-excursion
      (with-current-buffer "*borg-inbox*"
        (borg-test--goto "13 question")
        (borg-answer))
      (with-current-buffer (window-buffer)
        (should (equal (buffer-string) "8080"))
        (should (= fill-column 33))
        (borg-words-send))
      ;; She goes on in another window while borg answers, and stays there.
      (let ((elsewhere (split-window (get-buffer-window "*borg-inbox*"))))
        (select-window elsewhere)
        (switch-to-buffer (get-buffer-create "*borg-test-elsewhere*"))
        (borg-test--until (not (get-buffer "*borg-answer: work 13*")))
        (should (eq (selected-window) elsewhere))))
    (should (equal (borg-test--input) "8080"))))

(ert-deftest borg-test-a-sent-answer-returns-to-the-inbox-from-a-window-it-took-over ()
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 13 "question" "Which port?" '(directive . "d1")))
    (borg-test--write "answer.out" "Done.")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (save-window-excursion
      ;; Two windows side by side, which the words do not split further.
      (delete-other-windows)
      (switch-to-buffer "*borg-inbox*")
      (let ((code (split-window-right)))
        (set-window-buffer code (get-buffer-create "*borg-test-code*"))
        (borg-test--goto "13 question")
        (borg-answer)
        (should (eq (selected-window) code))
        (insert "8080")
        (borg-words-send)
        (borg-test--until (not (get-buffer "*borg-answer: work 13*")))
        (should (eq (window-buffer) (get-buffer "*borg-inbox*")))
        (should (eq (window-buffer code) (get-buffer "*borg-test-code*")))))))

(ert-deftest borg-test-a-result-is-accepted-with-a-comment-without-a-question ()
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 14 "result" "Coverage is at 90%." '(directive . "d1")))
    (borg-test--write "answer.out" "Done.")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Asked with a comment"))))
      (save-window-excursion
        (with-current-buffer "*borg-inbox*"
          (borg-test--goto "14 result")
          (borg-accept t))
        (with-current-buffer (window-buffer)
          ;; A header line shows %% as %.
          (should (equal header-line-format
                         (concat " C-c C-c accepts it and closes d1, C-c C-k cancels."
                                 "  Your comment on: Coverage is at 90%%.")))
          (insert "Nice.")
          (borg-words-send)
          (borg-test--until (not (get-buffer "*borg-accept: work 14*"))))))
    (should (member "answer 14 accept - --cube work" (borg-test--calls)))
    (should (equal (borg-test--input) "Nice."))))

(ert-deftest borg-test-a-comment-accepts-the-step-as-it-was-seen ()
  (borg-test--with-borg
    (borg-test--approval)
    (borg-test--write "answer.out" "Done.")
    (borg-test--write "fail-answer" "borg: the vinculum of work does not answer\n")
    (borg-test--open-approval)
    (let ((cube (car borg--cubes)))
      (cl-letf (((symbol-function 'y-or-n-p) (lambda (&rest _) (error "Asked with a comment"))))
        ;; Closed, it is opened, and no comment is written on it.
        (magit-section-hide (magit-current-section))
        (save-window-excursion
          (borg-accept t)
          (should (eq (window-buffer) (get-buffer "*borg-inbox*"))))
        (should-not (get-buffer "*borg-accept: work 12*"))
        (should-not (oref (magit-current-section) hidden))
        (save-window-excursion
          (borg-accept t)
          (with-current-buffer (window-buffer)
            (should (equal (buffer-name) "*borg-accept: work 12*"))
            (should (equal header-line-format
                           (concat " C-c C-c accepts it, C-c C-k cancels."
                                   "  Your comment on: commit on main: Fix it")))
            (insert "Thanks.")
            (ert-with-message-capture said
              (borg-words-send)
              (borg-test--until (string-match-p "does not answer" said)))
            (should-not borg--sending)
            ;; It changes while she writes, and is sent again as it was seen.
            (borg-test--approval (concat borg-test--draft "+three\n") "seal-2")
            (borg-test--event "inbox.changed" "12")
            (borg-test--until (equal (nth 2 (borg--draft cube 12)) "seal-2"))
            (borg-test--write "fail-answer" "borg: what item 12 would do has changed since it was shown\n")
            (ert-with-message-capture said
              (borg-words-send)
              (borg-test--until (string-match-p "has changed" said)))
            (should (equal (buffer-string) "Thanks."))))
        (should (equal (borg-test--calls "answer")
                       '("answer 12 accept --seen=seal-1 - --cube work"
                         "answer 12 accept --seen=seal-1 - --cube work")))
        ;; Looked at again, it is accepted with the words.
        (delete-file (expand-file-name "fail-answer" borg-test--dir))
        (with-current-buffer "*borg-inbox*"
          (borg-test--until (equal (nth 2 (borg--draft cube 12)) "seal-2"))
          (should (string-match-p "^ +\\+three$" (buffer-string)))
          (borg-test--goto "12 approval")
          (save-window-excursion
            (borg-accept t)
            (with-current-buffer (window-buffer)
              (should (equal (buffer-string) "Thanks."))
              (borg-words-send)
              (borg-test--until (not (get-buffer "*borg-accept: work 12*"))))))
        (should (equal (car (last (borg-test--calls "answer")))
                       "answer 12 accept --seen=seal-2 - --cube work"))
        (should (equal (borg-test--input) "Thanks."))))))

(ert-deftest borg-test-what-happens-is-shown-and-a-parked-directive-notifies ()
  (borg-test--with-borg
    (borg-mode 1)
    (borg-test--until (and borg--cubes (borg--cube-loaded (car borg--cubes))))
    (should (equal borg-mode-line ""))

    (borg-test--inbox (borg-test--item 12 "question" "Which port?" '(directive . "d1")))
    (borg-test--event)
    (borg-test--until (= (borg--waiting) 1))
    (should (string-match-p "borg:1" borg-mode-line))
    (should (equal alerts '(("question: Which port?" :title "borg: d1 waits for you" :category borg))))

    ;; A result parks nothing, and an item raises one notification.
    (borg-test--inbox (borg-test--item 12 "question" "Which port?" '(directive . "d1"))
                      (borg-test--item 13 "result" "Shipped." '(directive . "d2")))
    (borg-test--event)
    (borg-test--until (= (borg--waiting) 2))
    (should (= (length alerts) 1))

    (let ((borg-notify nil))
      (borg-test--inbox (borg-test--item 14 "approval" "land it" '(directive . "d1")))
      (borg-test--event)
      (borg-test--until (equal (mapcar (lambda (item) (alist-get 'id item))
                                       (borg--cube-items (car borg--cubes)))
                               '(14))))
    (should (= (length alerts) 1))

    ;; A drone that waits for your words parks its directive as well.
    (borg-test--inbox (borg-test--item 15 "turn" "drone-1 waits for your words"
                                       '(directive . "d1")))
    (borg-test--event)
    (borg-test--until (equal (mapcar (lambda (item) (alist-get 'id item))
                                     (borg--cube-items (car borg--cubes)))
                             '(15)))
    (should (borg--parked-p (car borg--cubes) "d1"))
    (should (equal alerts '(("turn: drone-1 waits for your words"
                             :title "borg: d1 waits for you" :category borg)
                            ("question: Which port?"
                             :title "borg: d1 waits for you" :category borg))))))

(ert-deftest borg-test-one-reading-at-a-time ()
  (borg-test--with-borg
    (borg-mode 1)
    (borg-test--until (and borg--cubes (borg--cube-loaded (car borg--cubes))))
    (borg-test--until (not (borg-test--calling)))
    (let ((cube (car borg--cubes))
          (before (length (borg-test--calls "ls "))))
      ;; Asked for often while one is under way, one more follows it.
      (dotimes (_ 5)
        (borg--read cube))
      (borg-test--until (and (zerop (borg--cube-reading cube))
                             (not (borg--cube-again cube))))
      (should (= (length (borg-test--calls "ls ")) (+ before 2)))
      (should (= (length (borg-test--calls "inbox --cube")) (+ before 2))))))

(ert-deftest borg-test-point-and-what-is-closed-stay ()
  (borg-test--with-borg
    (apply #'borg-test--inbox
           (append
            (mapcar (lambda (n) (borg-test--item n "question" (format "Question %d?" n) '(directive . "d1")))
                    (number-sequence 1 60))
            (list (borg-test--item 70 "question" "Elsewhere?" '(directive . "d2")))))
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 61))
    (with-current-buffer "*borg-inbox*"
      (should (eq (window-buffer) (current-buffer)))
      (borg-test--goto "40 question")
      (forward-char 7)
      (set-window-point nil (point))
      (set-window-start nil (save-excursion (forward-line -5) (point)))
      (let ((line (line-number-at-pos))
            (top (line-number-at-pos (window-start))))
        (borg--changed)
        (should (looking-at-p "question  Question 40\\?"))
        (should (= (window-point) (point)))
        ;; The window shows the same lines.
        (should (= (line-number-at-pos (window-start)) top))
        ;; An item that is gone leaves point on its line.
        (apply #'borg-test--inbox
               (seq-remove (lambda (item) (= (alist-get 'id item) 40))
                           (borg--cube-items (car borg--cubes))))
        (borg-refresh)
        (borg-test--until (= (borg--waiting) 60))
        (should (= (line-number-at-pos) line))
        (should (equal (alist-get 'id (cdr (borg--at 'borg-item-section))) 41)))

      ;; A directive that was closed stays closed.
      (borg-test--goto "  d2")
      (magit-section-hide (magit-current-section))
      (should (invisible-p (save-excursion (search-forward "70 question") (point))))
      (borg--changed)
      (should (looking-at-p "  d2"))
      (should (oref (magit-current-section) hidden))
      (should (invisible-p (save-excursion (search-forward "70 question") (point))))
      (should-not (invisible-p (save-excursion (goto-char (point-min))
                                               (search-forward "41 question")
                                               (point)))))))

;;; The overview

(ert-deftest borg-test-the-overview-shows-directives-drones-and-areas ()
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 12 "question" "Which port?" '(directive . "d1")
                                       '(drone . "drone-1"))
                      (borg-test--item 13 "result" "Done." '(directive . "d1-api")
                                       '(drone . "gone-7")))
    (borg-overview)
    (borg-test--until (and (= (borg--waiting) 2)
                           (borg--cube-directives (car borg--cubes))))
    (with-current-buffer "*borg*"
      (let ((text (buffer-string)))
        (should (string-match-p "^work  2 in your inbox\n" text))
        (should (string-match-p "^  d1  parked  /src/app  granted: commit\n    drone-1  idle  claude\n" text))
        (should (string-match-p "^    d1-api  delivered  alpha  .*(worktree)\n      alpha-2  blocked: Allow the tool\\?  claude opus high (l)\n" text))
        (should (string-match-p "^  d3  open  /srv/app on far\n    drone-3  idle  claude\n" text))
        (should-not (string-match-p "d0" text))
        (should (string-match-p "^  Areas\n    alpha  The API\n" text)))

      (borg-test--goto "alpha-2  blocked")
      (borg-visit)
      (should (equal (car shown) '("session:2" "block:2" nil)))
      ;; A drone on another machine is shown from the Rex server there.
      (borg-test--goto "drone-3  idle")
      (borg-visit)
      (should (equal (car shown) '("session:3" "block:3" "far")))
      ;; A directive leads to the drone that holds it.
      (borg-test--goto "  d1  parked")
      (borg-visit)
      (should (equal (car shown) '("session:1" "block:1" nil)))
      (goto-char (point-min))
      (should-error (borg-visit) :type 'user-error))

    ;; An item leads to the drone that raised it, or to the one that holds
    ;; its directive now.
    (save-window-excursion
      (borg-inbox)
      (borg-test--goto "12 question")
      (borg-visit)
      (should (equal (car shown) '("session:1" "block:1" nil)))
      (borg-test--goto "13 result")
      (borg-visit)
      (should (equal (car shown) '("session:2" "block:2" nil))))))

(ert-deftest borg-test-a-cube-that-does-not-answer-is-shown-as-such ()
  (borg-test--with-borg
    (borg-test--write "cubes.json" '((cubes . [((name . "broken")) ((name . "work"))])))
    (borg-test--write "fail-broken" "borg: the vinculum of cube broken did not start\n")
    (borg-overview)
    (borg-test--until (and (cdr borg--cubes)
                           (borg--cube-error (car borg--cubes))
                           (borg--cube-directives (cadr borg--cubes))))
    (with-current-buffer "*borg*"
      (should (string-match-p "^broken\n +the vinculum of cube broken did not start\n"
                              (buffer-string)))
      (should (string-match-p "^work\n  d1  open" (buffer-string))))

    ;; An inbox that cannot be read says so, and keeps what it had.
    (let ((work (cadr borg--cubes)))
      (borg-test--write "fail-inbox-work" "borg: the database is locked\n")
      (borg-refresh)
      (borg-test--until (borg--cube-error work))
      (save-window-excursion
        (borg-inbox)
        (should (string-match-p "^work\n +the database is locked\n" (buffer-string))))
      (delete-file (expand-file-name "fail-inbox-work" borg-test--dir))
      (borg-refresh)
      (borg-test--until (not (borg--cube-error work))))

    ;; A cube that is no longer listed is no longer followed.
    (let ((watch (borg--cube-watch (cadr borg--cubes))))
      (should (process-live-p watch))
      (borg-test--write "cubes.json" '((cubes . [])))
      (borg-refresh)
      (borg-test--until (not borg--cubes))
      (should-not (process-live-p watch)))
    (with-current-buffer "*borg*"
      (should (string-match-p "There is no cube yet" (buffer-string))))))

(ert-deftest borg-test-a-program-that-is-missing-answers-as-a-failure ()
  (let ((borg-program "/nowhere/borg")
        answer)
    (borg--call '("ls") (lambda (ok text) (setq answer (list ok text))))
    (borg-test--until answer)
    (should-not (car answer))
    (should (stringp (cadr answer)))
    (should-error (borg-mode 1) :type 'user-error)
    (should-not borg-mode)))

;;; The record of a directive

(ert-deftest borg-test-the-record-of-a-directive-tells-what-happened ()
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 13 "result" "Done." '(directive . "d9")
                                       '(drone . "drone-9")))
    (borg-test--write
     "record.out"
     '((directive . "d1") (state . "open")
       (entries
        . [((at . "2026-12-06T13:12:41+01:00") (who . "Queen") (kind . "words")
            (text . "Make it blue."))
           ((at . "2026-12-06T13:12:41+01:00") (who . "drone-1") (kind . "started")
            (text . "claude, opus, l, high"))
           ((at . "2026-12-06T13:13:00+01:00") (who . "drone-1") (kind . "item")
            (text . "Which blue?\n\nNavy or sky?")
            (item . ((id . 1) (kind . "question") (title . "Which blue?") (drone . "drone-1")
                     (closed . "2026-12-06T13:20:00+01:00") (verdict . "answered")
                     (answer . "Navy."))))
           ((at . "2026-12-06T13:30:00+01:00") (who . "drone-1") (kind . "report")
            (text . "It is navy."))
           ((at . "2026-12-06T13:30:01+01:00") (who . "drone-1") (kind . "item")
            (item . ((id . 2) (kind . "result") (title . "result of d1") (drone . "drone-1")
                     (closed . "2026-12-06T13:40:00+01:00") (verdict . "moot")
                     (answer . "the Queen spoke to its drone"))))
           ((at . "2026-12-06T13:50:00+01:00") (who . "drone-1") (kind . "ended")
            (text . "its terminal is gone"))
           ((at . "2026-12-06T13:50:00+01:00") (who . "drone-1") (kind . "item")
            (item . ((id . 3) (kind . "gone") (drone . "drone-1")
                     (title . "no drone works on d1: drone-1 ended, its terminal is gone"))))])))
    (borg-overview)
    (borg-test--until (and (= (borg--waiting) 1)
                           (borg--cube-directives (car borg--cubes))))
    (save-window-excursion
      (with-current-buffer "*borg*"
        (borg-test--goto "drone-1  idle")
        (borg-record))
      (set-buffer (window-buffer))
      (should (equal (buffer-name) "*borg-record: work d1*"))
      (borg-test--until (string-match-p "It is navy" (buffer-string)))
      (should (member "record d1 --cube work --json" (borg-test--calls)))
      (let ((time "[0-9]\\{4\\}-[0-9]\\{2\\}-[0-9]\\{2\\} [0-9]\\{2\\}:[0-9]\\{2\\}"))
        (dolist (want (list "^d1  open\n\n"
                            (concat "^  " time "  Queen\n      Make it blue\\.\n\n")
                            (concat "^  " time "  drone-1 started\n      claude, opus, l, high\n\n")
                            (concat "^  " time "  item 1, question from drone-1\n      answered " time
                                    "\n      Which blue\\?\n\n      Navy or sky\\?\n\n")
                            (concat "^  " time "  drone-1, report\n      It is navy\\.\n\n")
                            (concat "^  " time "  item 2, result from drone-1: result of d1\n      moot "
                                    time ": the Queen spoke to its drone\n\n")
                            (concat "^  " time "  drone-1 ended\n      its terminal is gone\n\n")
                            (concat "^  " time "  item 3, gone from drone-1: no drone works on d1:"
                                    " drone-1 ended, its terminal is gone\n      It waits for you\\.\n")))
          (should (string-match-p want (buffer-string)))))
      ;; It is read again when asked, and when something happens.
      (let ((reads (length (borg-test--calls "record"))))
        (revert-buffer)
        (borg-test--until (> (length (borg-test--calls "record")) reads))
        (setq reads (length (borg-test--calls "record")))
        (borg-test--event)
        (borg-test--until (> (length (borg-test--calls "record")) reads)))
      ;; What a reading reads after a later one began is not shown.
      (borg-test--until (not (borg-test--calling)))
      (borg-test--write "record.out" '((directive . "d1") (state . "closed") (entries . [])))
      (borg--read-record (current-buffer))
      (setq borg--record-read (list 'later))
      (borg-test--until (not (borg-test--calling)))
      (should (string-match-p "^d1  open\n" (buffer-string)))
      (revert-buffer)
      (borg-test--until (string-match-p "^d1  closed\n" (buffer-string)))
      ;; It closes the directive it shows.
      (let (asked)
        (cl-letf (((symbol-function 'y-or-n-p) (lambda (prompt) (push prompt asked) nil)))
          (goto-char (point-max))
          (borg-close))
        (should (equal asked '("Close the directive d1 and end its drones? ")))))

    ;; Where a directive has no drone, RET shows its record.
    (borg-test--write "fail-record" "borg: directive d9: not found\n")
    (save-window-excursion
      (borg-inbox)
      (borg-test--goto "13 result")
      (borg-visit)
      (should (equal (buffer-name) "*borg-record: work d9*"))
      (borg-test--until (string-match-p "directive d9: not found" (buffer-string)))
      (should (member "record d9 --cube work --json" (borg-test--calls))))))

;;; Terminals

(ert-deftest borg-test-a-directive-is-closed-after-a-question ()
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 12 "question" "Which port?" '(directive . "d1")
                                       '(drone . "drone-1"))
                      (borg-test--item 13 "result" "Done." '(directive . "d9")))
    (borg-test--write "close.out" "Closed d1-api.")
    (borg-overview)
    (borg-test--until (and (= (borg--waiting) 2)
                           (borg--cube-directives (car borg--cubes))))
    (with-current-buffer "*borg*"
      (let (asked)
        (cl-letf (((symbol-function 'y-or-n-p) (lambda (prompt) (push prompt asked) nil)))
          (borg-test--goto "alpha-2  blocked")
          (borg-close)
          (borg-test--goto "  d3  open")
          (borg-close '(4)))
        (should (equal asked '("Close the directive d3 and end its drones, without the teardown command? "
                               "Close the directive d1-api and end its drones? ")))
        (should-not (borg-test--calls "close")))
      (cl-letf (((symbol-function 'y-or-n-p) #'always))
        (borg-test--goto "alpha-2  blocked")
        (borg-close)
        (borg-test--until (borg-test--calls "close"))
        (borg-test--goto "  d3  open")
        (borg-close '(4))
        (borg-test--until (= (length (borg-test--calls "close")) 2))
        (goto-char (point-min))
        (should-error (borg-close) :type 'user-error)))
    (should (equal (borg-test--calls "close")
                   '("close d1-api --cube work" "close --no-teardown d3 --cube work")))
    ;; On an item it is the item's directive, also one that borg does
    ;; not list.
    (borg-inbox)
    (with-current-buffer "*borg-inbox*"
      (cl-letf (((symbol-function 'y-or-n-p) #'always))
        (borg-test--goto "12 question")
        (borg-close)
        (borg-test--until (member "close d1 --cube work" (borg-test--calls)))
        (borg-test--goto "13 result")
        (borg-close)
        (borg-test--until (member "close d9 --cube work" (borg-test--calls)))))))

(ert-deftest borg-test-a-close-that-borg-refuses-says-why ()
  (borg-test--with-borg
    (borg-test--write "fail-close" "the teardown failed: still busy")
    (borg-overview)
    (borg-test--until (and borg--cubes (borg--cube-directives (car borg--cubes))))
    (let ((reads (length (borg-test--calls "ls")))
          messages)
      (cl-letf (((symbol-function 'y-or-n-p) #'always)
                ((symbol-function 'message)
                 (lambda (format &rest args) (push (apply #'format-message format args) messages))))
        (with-current-buffer "*borg*"
          (borg-test--goto "  d3  open")
          (borg-close))
        (borg-test--until (member "borg: the teardown failed: still busy" messages)))
      ;; Its drones may have ended all the same.
      (borg-test--until (> (length (borg-test--calls "ls")) reads)))))

(ert-deftest borg-test-a-terminal-is-shown-with-rexel ()
  (let ((terminal (generate-new-buffer "*terminal*"))
        calls popped)
    (unwind-protect
        (cl-letf (((symbol-function 'require)
                   (let ((require (symbol-function 'require)))
                     (lambda (feature &rest args)
                       (or (eq feature 'rexel) (apply require feature args)))))
                  ((symbol-function 'rexel-block-buffer)
                   (lambda (block) (and (equal block "block:1") terminal)))
                  ((symbol-function 'rexel--connect-directory)
                   (lambda (callback &rest _) (funcall callback 'conn)))
                  ((symbol-function 'rexel--hosts)
                   (lambda () '((nil "/run/rex.sock") ("far" "ssh://far"))))
                  ((symbol-function 'rexel--connect)
                   (lambda (host callback) (funcall callback (car host))))
                  ((symbol-function 'rexel--with-session)
                   (lambda (conn session callback)
                     (push (list 'attach conn session) calls)
                     (funcall callback 'view)))
                  ((symbol-function 'rexel--pop-to-block)
                   (lambda (conn block &rest _)
                     (push (list 'pop conn block) calls)
                     popped)))
          (save-window-excursion
            ;; A terminal Emacs shows already is shown.
            (borg-show-block "session:1" "block:1")
            (should (eq (window-buffer) terminal))
            (should-not calls)
            ;; Any other is shown once its session is attached.
            (setq popped t)
            (borg-show-block "session:2" "block:2")
            (should (equal calls '((pop conn "block:2") (attach conn "session:2"))))
            (setq popped nil)
            (ert-with-message-capture said
              (borg-show-block "session:2" "block:3")
              (should (string-match-p "the terminal is gone" said)))
            ;; One on another machine is shown from the Rex server there.
            (setq popped t calls nil)
            (borg-show-block "session:4" "block:4" "far")
            (should (equal calls '((pop "far" "block:4") (attach "far" "session:4"))))
            (should-error (borg-show-block "session:4" "block:4" "nowhere")
                          :type 'user-error)))
      (kill-buffer terminal))))

;;; Starting a directive

(ert-deftest borg-test-a-directive-starts-with-words ()
  (borg-test--with-borg
    (borg-test--write "new.out" '((directive . "d9") (drone . "drone-9") (dir . "/src/app")
                                  (rex_session . "session:9") (rex_block . "block:9")))
    (borg-test--write "fail-new" "borg: /nowhere is not a directory\n")
    (save-window-excursion
      (borg-new-words '("--dir=~/src/app" "--worktree" "--grant=commit" "--grant=run:make test"))
      (should borg-words-mode)
      ;; Its header names no keys.
      (should (equal header-line-format " Your words for the drone."))
      (should-error (borg-words-send) :type 'user-error)
      (insert "Fix the login.\n\nIt fails for names with a space.\n")
      (ert-with-message-capture said
        (borg-words-send)
        ;; It is sent once, also from the buffer shown again.
        (should-error (borg-words-send) :type 'user-error)
        (borg-new-words '("--dir=~/src/app" "--worktree" "--grant=commit" "--grant=run:make test"))
        (should (equal (buffer-string) "Fix the login.\n\nIt fails for names with a space.\n"))
        (should-error (borg-words-send) :type 'user-error)
        (borg-test--until (string-match-p "borg: /nowhere is not a directory" said))
        (should (equal (borg-test--calls "new --dir")
                       (list (concat "new --dir=" (expand-file-name "~/src/app")
                                     " --worktree --grant=commit --grant=run:make test --json -"))))
        (should (equal (borg-test--input)
                       "Fix the login.\n\nIt fails for names with a space.")))
      ;; Words that started nothing are kept.
      (should (get-buffer "*borg-directive*"))
      (should-not shown)

      (delete-file (expand-file-name "fail-new" borg-test--dir))
      (ert-with-message-capture said
        (borg-words-send)
        (borg-test--until shown)
        (should (string-match-p "borg: drone-9 started for d9 in /src/app" said)))
      (should (equal shown '(("session:9" "block:9" nil))))
      (should-not (get-buffer "*borg-directive*"))

      ;; A directory on another machine is passed on as it was named, and
      ;; what borg has to say about the start is shown.
      (borg-test--write "new.out" '((directive . "d10") (drone . "drone-10") (host . "far")
                                    (dir . "/srv/~app")
                                    (rex_session . "session:10") (rex_block . "block:10")
                                    (text . "It is named by its first words.")))
      (borg-new-words '("--dir=/srv/~app" "--host=far"))
      (insert "Look around.")
      (ert-with-message-capture said
        (borg-words-send)
        (borg-test--until (cdr shown))
        (should (string-match-p
                 "borg: drone-10 started for d10 in /srv/~app on far\nIt is named by its first words\\."
                 said)))
      (should (equal (car (last (borg-test--calls "new --dir")))
                     "new --dir=/srv/~app --host=far --json -"))
      (should (equal (car shown) '("session:10" "block:10" "far"))))))

(ert-deftest borg-test-the-words-of-a-directive-say-what-it-starts-with ()
  (borg-test--with-borg
    (borg-test--write "dry-run.out"
                      '((dir . "/src/app") (area . "alpha") (workspace . "worktree")
                        (workflow . "talk") (plan . t) (grants . ["commit" "run:make test"])
                        (runs . ((size . "l") (effort . "xhigh") (harness . "claude")
                                 (model . "opus") (subscription . "max")))
                        (reviews . [((name . "claude:xl") (by . "claude") (size . "xl") (effort . "max"))
                                    ((name . "other") (optional . t) (by . "other")
                                     (size . "l") (effort . "high"))])))
    (save-window-excursion
      (borg-new-words '("--dir=~/src/app" "--worktree" "--effort=xhigh"))
      (borg-test--until
       (equal header-line-format
              (concat " claude/opus xhigh (l, max) · reviews claude:xl:max other?:l:high"
                      " · talk, plan first · worktree of /src/app, area alpha"
                      " · grants commit, run:make test")))
      (should (equal (borg-test--calls "new --dry-run")
                     (list (concat "new --dry-run --dir=" (expand-file-name "~/src/app")
                                   " --worktree --effort=xhigh --json"))))
      ;; Where it would not start, the header says why.
      (borg-test--write "fail-dry-run" "borg: no body at the size xl is left: max is exhausted\n")
      (borg-new-words '("--dir=/src/app" "--size=xl"))
      (borg-test--until
       (string-match-p "It would not start: no body at the size xl is left: max is exhausted"
                       header-line-format))
      (should-not (borg-test--calls "new --dir")))))

(ert-deftest borg-test-what-a-directive-starts-with-is-said-in-one-line ()
  ;; A review under a model that was named has that model in place of a size.
  (should (equal (borg--starts-with
                  '((dir . "/srv/app") (host . "far") (workflow . "auto")
                    (runs . ((effort . "high") (harness . "codex") (model . "gpt")))
                    (reviews . (((name . "codex") (by . "codex") (model . "gpt") (effort . "high"))))))
                 "codex/gpt high · reviews codex:gpt:high · auto · /srv/app on far"))
  (should (equal (borg--starts-with
                  '((dir . "/src/app") (workflow . "auto")
                    (runs . ((size . "m") (effort . "low") (harness . "claude") (model . "sonnet")))))
                 "claude/sonnet low (m) · no reviews · auto · /src/app")))

(ert-deftest borg-test-the-options-of-a-directive-are-changed-from-its-words ()
  (borg-test--with-borg
    (borg-test--write "new.out" '((directive . "d9") (drone . "drone-9") (dir . "/src/app")
                                  (rex_session . "session:9") (rex_block . "block:9")))
    (save-window-excursion
      (let ((transient-values '((borg-new "--worktree")))
            menus)
        ;; The menu is set up as far as its value.
        (cl-letf (((symbol-function 'transient-setup)
                   (lambda (name _layout _edit &rest params)
                     (push (cons name (oref (transient--init-prefix name params) value))
                           menus))))
          (borg-new-words '("--dir=~/src/app" "--effort=xhigh"))
          (insert "Fix the login.")
          (should (eq (key-binding (kbd "C-c C-o")) #'borg-words-options))
          ;; The menu is shown with what she chose, as she chose it, also
          ;; where she saved another value for it.
          (borg-words-options)
          (should (equal menus '((borg-new "--dir=~/src/app" "--effort=xhigh"))))
          ;; Her words stay for what she chooses there.
          (borg-new-words '("--dir=~/src/app" "--reviews=other?,claude:xl:max"))
          (should (equal (buffer-string) "Fix the login."))
          (borg-words-options)
          (should (equal (car menus)
                         '(borg-new "--dir=~/src/app" "--reviews=other?,claude:xl:max")))
          (borg-words-send)
          (should-error (borg-words-options) :type 'user-error)
          (borg-test--until shown)
          (should (equal (borg-test--calls "new --dir")
                         (list (concat "new --dir=" (expand-file-name "~/src/app")
                                       " --reviews=other?,claude:xl:max --json -"))))))
      ;; Other words have no options.
      (borg--write-words "*borg-test-words*" "Your answer" "answers" #'ignore)
      (unwind-protect
          (should-error (borg-words-options) :type 'user-error)
        (kill-buffer "*borg-test-words*")))))

(ert-deftest borg-test-reviews-are-read-with-commas-between-them ()
  (cl-letf (((symbol-function 'completing-read-multiple)
             (lambda (_prompt collection &rest _)
               (should (member "other?" collection))
               (should (member "none" collection))
               (should (eq (keymap-lookup crm-local-completion-map "?") #'self-insert-command))
               '("other?" "claude:xl:max"))))
    (should (equal (borg--read-reviews "--reviews=" nil nil) "other?,claude:xl:max")))
  (should (member "--reviews=" (flatten-tree (transient-get-suffix 'borg-new "-r")))))

(ert-deftest borg-test-a-directive-is-written-in-markdown ()
  (skip-unless (borg--markdown-p 'markdown-ts-mode))
  (borg-test--with-borg
    (save-window-excursion
      (borg-new-words '("--dir=/src/app"))
      (should (eq major-mode 'markdown-ts-mode))
      (should borg-words-mode)
      (should (eq (key-binding (kbd "C-c C-c")) #'borg-words-send))
      ;; In a table too.
      (insert "| port | use |\n|---|---|\n| 80 | web |\n")
      (goto-char (point-min))
      (markdown-ts-in-table-mode 1)
      (should (eq (key-binding (kbd "C-c C-c")) #'borg-words-send)))))

(ert-deftest borg-test-a-directive-is-written-as-text-without-the-grammars-of-markdown ()
  (borg-test--with-borg
    (cl-letf (((symbol-function 'treesit-ready-p) #'ignore))
      (save-window-excursion
        (borg-new-words '("--dir=/src/app"))
        (should (eq major-mode 'text-mode))
        (should borg-words-mode)
        (should (eq (key-binding (kbd "C-c C-c")) #'borg-words-send))))))

(ert-deftest borg-test-a-drone-is-asked-for-an-area ()
  (borg-test--with-borg
    (borg-test--write "area.out" '((directive . "d9") (drone . "drone-9") (dir . "/src/app")
                                   (rex_session . "session:9") (rex_block . "block:9")))
    (ert-with-message-capture said
      (borg-area-add "/src/app/")
      (borg-test--until shown)
      (should (string-match-p "borg: drone-9 started for d9 in /src/app" said)))
    (should (equal shown '(("session:9" "block:9" nil))))
    (borg-area-add "/src/web" "play")
    (borg-test--until (cdr shown))
    (should (equal (borg-test--calls "area")
                   '("area add /src/app/ --json" "area add /src/web --json --cube play")))
    (should-error (borg-area-add "/ssh:far:/srv/app") :type 'user-error)))

(ert-deftest borg-test-settings-are-visited-and-say-what-a-directive-starts-with ()
  (borg-test--with-borg
    (let* ((file (lambda (name) (expand-file-name name borg-test--dir)))
           (visits (lambda (name)
                     (equal (buffer-file-name (window-buffer)) (funcall file name))))
           (save (lambda ()
                   (with-current-buffer (window-buffer)
                     (insert "\n")
                     (save-buffer))))
           offered)
      (dolist (dir '("config/workflows" "work/areas/alpha" "play"))
        (make-directory (funcall file dir) t))
      (dolist (name '("config/subscriptions.toml" "config/workflows/talk.md"
                      "work/cube.toml" "work/areas/alpha/area.md" "play/cube.toml"))
        (borg-test--write name ""))
      (borg-test--write "cubes.json"
                        `((config . ,(funcall file "config"))
                          (cubes . [((name . "play") (home . ,(funcall file "play")))
                                    ((name . "work") (home . ,(funcall file "work"))
                                     (default . t))])))
      (borg-test--write "dry-run.out"
                        '((dir . "/src") (workflow . "talk") (plan . t)
                          (runs . ((size . "l") (effort . "high") (harness . "claude")
                                   (model . "opus") (subscription . "max")))))
      (unwind-protect
          (save-window-excursion
            ;; The default cube's own settings, without a question.
            (borg-config)
            (borg-test--until (funcall visits "work/cube.toml"))
            (ert-with-message-capture said
              (funcall save)
              (borg-test--until
               (string-match-p (concat "borg: a directive would start with claude/opus high"
                                       " (l, max) · no reviews · talk, plan first · /src")
                               said)))
            (should (equal (borg-test--calls "new") '("new --dry-run --cube work --json")))
            ;; Settings that start no directive.
            (borg-test--write "fail-dry-run" "borg: there is no workflow none\n")
            (ert-with-message-capture said
              (funcall save)
              (borg-test--until
               (string-match-p "borg: a directive would not start: there is no workflow none"
                               said)))
            (delete-file (funcall file "fail-dry-run"))
            ;; With a prefix argument, every file there is, each with its place.
            (cl-letf (((symbol-function 'completing-read)
                       (lambda (prompt collection &rest args)
                         (setq offered
                               (list prompt (mapcar #'car collection) (nth 4 args)
                                     (funcall (plist-get completion-extra-properties
                                                         :annotation-function)
                                              "subscriptions.toml")))
                         "area alpha of work")))
              (borg-config t)
              (borg-test--until (funcall visits "work/areas/alpha/area.md")))
            (should (equal offered
                           (list "Settings (default cube.toml of work): "
                                 '("cube.toml of work" "cube.toml of play" "subscriptions.toml"
                                   "workflow talk" "area alpha of work")
                                 "cube.toml of work"
                                 (concat "  " (abbreviate-file-name
                                               (funcall file "config/subscriptions.toml"))))))
            (funcall save)
            (borg-test--until
             (member "new --dry-run --cube work --area alpha --json" (borg-test--calls "new")))
            ;; Without a cube there is nothing to visit.
            (borg-test--write "cubes.json" `((config . ,(funcall file "config")) (cubes . [])))
            (ert-with-message-capture said
              (borg-config)
              (borg-test--until (string-match-p "borg: you have no cube yet" said))))
        (dolist (buffer (buffer-list))
          (when-let* ((visited (buffer-file-name buffer))
                      ((file-in-directory-p visited borg-test--dir)))
            (kill-buffer buffer)))))))

(ert-deftest borg-test-the-menu-starts-where-the-directive-belongs ()
  (borg-test--with-borg
    (let* ((root (file-name-as-directory (file-truename (make-temp-file "borg-test-app" t))))
           (app (directory-file-name (expand-file-name "app" root)))
           (web (expand-file-name "web" app))
           (deep (file-name-as-directory (expand-file-name "pages" web)))
           (twin (expand-file-name "twin" root))
           (elsewhere (file-name-as-directory (expand-file-name "notes" root)))
           (dir-of (lambda (dir) (concat "--dir=" (abbreviate-file-name dir))))
           (listing (lambda (&rest more)
                      (borg-test--write
                       "ls-work.json"
                       `((cube . "work") (directives . []) ,@more
                         (areas . [((name . "backend") (description . "The API")
                                    (projects . [,app]))
                                   ((name . "web") (description . "The client")
                                    (projects . [,web]))
                                   ((name . "far-off") (description . "Elsewhere")
                                    (host . "far") (projects . [,elsewhere]))
                                   ((name . "one") (description . "A") (projects . [,twin]))
                                   ((name . "two") (description . "B") (projects . [,twin]))])))
                      (borg-test--event))))
      (unwind-protect
          (progn
            (dolist (dir (list deep twin elsewhere))
              (make-directory dir t))
            (borg-test--write "cubes.json" '((cubes . [((name . "work") (home . "/cubes/work")
                                                        (default . t))])))
            ;; Before the cube is read, it is the current directory.
            (let ((default-directory elsewhere))
              (should (equal (borg--new-value) (list (funcall dir-of elsewhere)))))
            (borg-mode 1)
            (funcall listing)
            (borg-test--until (and borg--cubes (borg--cube-areas (car borg--cubes))
                                   (= (length (borg--cube-areas (car borg--cubes))) 5)))
            ;; In a project of an area: that project and area, the deepest
            ;; one first.
            (let ((default-directory (file-name-as-directory (expand-file-name "src" app))))
              (should (equal (borg--new-value) (list (funcall dir-of app) "--area=backend"))))
            (let ((default-directory deep))
              (should (equal (borg--new-value) (list (funcall dir-of web) "--area=web"))))
            ;; A project of two areas, and one on another machine, are no
            ;; area's.
            (let ((default-directory (file-name-as-directory twin)))
              (should (equal (borg--new-value)
                             (list (funcall dir-of (file-name-as-directory twin))))))
            (let ((default-directory elsewhere))
              (should (equal (borg--new-value) (list (funcall dir-of elsewhere))))
              ;; With a prefix argument it is the cube's directory.
              (let ((current-prefix-arg '(4)))
                (should (equal (borg--new-value) '("--cube-dir"))))
              ;; Where the cube has a directory, the directive starts there.
              (funcall listing '(dir . "/cubes/desk"))
              (borg-test--until (borg--cube-dir (car borg--cubes)))
              (should-not (borg--new-value)))
            (let ((default-directory deep))
              (should (equal (borg--new-value) (list (funcall dir-of web) "--area=web")))))
        (delete-directory root t)))))

(ert-deftest borg-test-the-menu-says-what-a-drone-runs-on ()
  (borg-test--with-borg
    (let ((listing (lambda (start)
                     (borg-test--write
                      "ls-work.json"
                      `((cube . "work") (directives . []) (areas . []) (start . ,start)))
                     (borg-test--event)))
          (size (lambda ()
                  (alist-get 'size (borg--cube-start (car borg--cubes))))))
      (borg-test--write "cubes.json" '((cubes . [((name . "work") (home . "/cubes/work")
                                                  (default . t))])))
      ;; Before the cube is read, the heading names nothing.
      (should (equal (borg--new-runs-on) "What it runs on"))
      (borg-mode 1)
      (funcall listing '((size . "l") (effort . "high") (harness . "claude") (model . "opus")))
      (borg-test--until (and borg--cubes (equal (funcall size) "l")))
      (should (equal (borg--new-runs-on)
                     "It runs on claude opus (size l) at the effort high, or on what its area or you name"))
      ;; Where no body is to be had now, it names the size alone.
      (funcall listing '((size . "xl") (effort . "xhigh")))
      (borg-test--until (equal (funcall size) "xl"))
      (should (equal (borg--new-runs-on)
                     "It runs on a model of the size xl at the effort xhigh, or on what its area or you name"))
      ;; A cube that the menu names is the one that counts.
      (cl-letf (((symbol-function 'transient-get-value) (lambda () '("--cube=other"))))
        (should (equal (borg--new-runs-on) "What it runs on")))
      (cl-letf (((symbol-function 'transient-get-value) (lambda () '("--cube=work"))))
        (should (string-prefix-p "It runs on a model of the size xl" (borg--new-runs-on)))))
    ;; The sizes and the efforts are offered.
    (should (member "xl" (flatten-tree (transient-get-suffix 'borg-new "-s"))))
    (should (member "xhigh" (flatten-tree (transient-get-suffix 'borg-new "-e"))))))

(ert-deftest borg-test-grants-are-read-one-by-one ()
  (let ((answers '("commit" "run:make test, twice" ""))
        prompts)
    (cl-letf (((symbol-function 'completing-read)
               (lambda (prompt &rest _)
                 (push prompt prompts)
                 (should (eq (keymap-lookup minibuffer-local-completion-map "SPC")
                             #'self-insert-command))
                 (pop answers))))
      (should (equal (borg--read-grants "--grant=" nil nil)
                     '("commit" "run:make test, twice")))
      (should (equal (car prompts)
                     "--grant=(commit, run:make test, twice; empty to end) ")))))

(ert-deftest borg-test-the-menu-offers-the-workflows-there-are ()
  (borg-test--with-borg
    (borg-test--write "ls-work.json"
                      '((cube . "work") (directives . []) (areas . [])
                        (workflows . ["auto" "mine" "talk"])))
    (borg-mode 1)
    (borg-test--until (and borg--cubes (borg--cube-loaded (car borg--cubes))))
    (cl-letf (((symbol-function 'completing-read)
               (lambda (_prompt collection &rest _) collection)))
      (should (equal (borg--read-workflow "--workflow=" nil nil)
                     '("auto" "mine" "talk"))))
    (should (member "--workflow=" (flatten-tree (transient-get-suffix 'borg-new "-W"))))))

;;; Presence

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

;;; Plans

(ert-deftest borg-test-a-plan-is-accepted-from-its-drones-terminal ()
  (borg-test--with-borg
    (borg-test--write "answer.out" "Accepted.")
    (borg-mode 1)
    (borg-test--until (and borg--cubes (borg--cube-loaded (car borg--cubes))))
    ;; A plan parks its directive, so it is notified of.
    (borg-test--inbox (borg-test--item 17 "plan" "The plan for d1"
                                       '(directive . "d1") '(drone . "drone-1")
                                       '(body . "Build the parser.")))
    (borg-test--event)
    (borg-test--until (= (borg--waiting) 1))
    (should (equal (caar alerts) "plan: The plan for d1"))
    (let ((terminal (generate-new-buffer "*terminal*"))
          (other (generate-new-buffer "*other terminal*"))
          asked)
      (unwind-protect
          (cl-letf (((symbol-function 'rexel-block-id)
                     (lambda (&optional buffer)
                       (cdr (assq (or buffer (current-buffer))
                                  (list (cons terminal "block:1") (cons other "block:3"))))))
                    ((symbol-function 'y-or-n-p)
                     (lambda (prompt) (push prompt asked) t)))
            ;; The terminal of another drone has no plan to accept.
            (with-current-buffer other
              (should-error (borg-accept-plan) :type 'user-error))
            ;; borg types nothing into the terminal you are in, so the
            ;; drone gets the news with your next prompt there.
            (ert-with-message-capture said
              (let ((borg-presence-mode t))
                (with-current-buffer terminal
                  (borg-accept-plan))
                (borg-test--until (string-match-p "drone-1 gets the news with your next prompt" said))))
            (should (equal asked '("Accept the plan of drone-1 for d1? ")))
            (should (member "answer 17 accept --cube work" (borg-test--calls))))
        (kill-buffer terminal)
        (kill-buffer other)))))

(ert-deftest borg-test-a-plan-is-answered-with-what-to-change ()
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 17 "plan" "The plan for d1"
                                       '(directive . "d1") '(drone . "drone-1")))
    (borg-test--write "answer.out" "drone-1 gets your words as mail.")
    (borg-inbox)
    (borg-test--until (= (borg--waiting) 1))
    (save-window-excursion
      (with-current-buffer "*borg-inbox*"
        (borg-test--goto "17 plan")
        (borg-refuse))
      (with-current-buffer (window-buffer)
        (insert "Leave the printer out.")
        (borg-words-send)
        (borg-test--until (not (get-buffer "*borg-change: work 17*")))))
    (should (member "answer 17 - --cube work" (borg-test--calls)))
    (should (equal (borg-test--input) "Leave the printer out."))))

;;; For other packages

(ert-deftest borg-test-other-packages-read-what-is-known ()
  "The hook runs when it changes, and the closed directive is left out."
  (borg-test--with-borg
    (borg-test--inbox (borg-test--item 12 "question" "Which port?" '(directive . "d1")))
    (let* ((changes 0)
           (borg-changed-hook (list (lambda () (cl-incf changes)))))
      (borg-mode 1)
      (borg-test--until (and (borg-items) (borg-directives)))
      (should (> changes 0))
      (should (equal (mapcar (lambda (pair) (alist-get 'id (cdr pair))) (borg-directives))
                     '("d1" "d1-api" "d3")))
      (pcase-let ((`((,cube . ,item)) (borg-items)))
        (should (equal (borg-cube-name cube) (borg--cube-name (car borg--cubes))))
        (should (equal (alist-get 'title item) "Which port?"))
        (should-not (borg-errors))
        (setf (borg--cube-error cube) "no vinculum")
        (should (equal (borg-errors) `((,cube . "no vinculum"))))))))

(provide 'borg-test)
;;; borg-test.el ends here
