-- Run with the real CLI: SEMANTIC_REVIEW_BIN=... nvim --headless -u NONE -l this-file
local root = vim.fn.getcwd()
local repository = vim.fn.tempname()
vim.fn.mkdir(repository, "p")
local environment = {
  GIT_CONFIG_GLOBAL = "/dev/null",
  GIT_CONFIG_NOSYSTEM = "1",
  GIT_AUTHOR_NAME = "Test",
  GIT_AUTHOR_EMAIL = "test@example.invalid",
  GIT_COMMITTER_NAME = "Test",
  GIT_COMMITTER_EMAIL = "test@example.invalid",
}

local function git(...)
  local result = vim.system({ "git", "-C", repository, ... }, { text = true, env = environment }):wait()
  assert(result.code == 0, result.stderr)
  return vim.trim(result.stdout)
end

local function write(path, contents)
  vim.fn.mkdir(vim.fn.fnamemodify(repository .. "/" .. path, ":h"), "p")
  vim.fn.writefile(vim.split(contents, "\n", { plain = true }), repository .. "/" .. path)
end

local function run()
  local binary = vim.env.SEMANTIC_REVIEW_BIN or root .. "/bin/semantic-review"
  assert(vim.fn.executable(binary) == 1, "build the CLI first: go build -o bin/semantic-review ./cmd/semantic-review")
  git("init", "-q")
  write("sample.go", "package sample\n// Before\nfunc Changed() { println(1) }\nfunc Deleted() {}")
  write("use.go", "package sample\nfunc Use() { Changed() }")
  write("one/cache.go", "package cache\nfunc One() { println(1) }")
  write("two/cache.go", "package cache\nfunc Two() { println(1) }")
  write("sample_test.go", "package sample_test\nfunc Inspect() { println(1) }")
  write("imports/first.go", 'package imports\nimport old "fmt"\n')
  write("imports/second.go", 'package imports\nimport old "fmt"\n')
  write("gone/old.go", "package retired\nfunc Old() {}")
  write("receiver/types.go", "package receiver\ntype Worker struct { Count int }\ntype Tone int\ntype Box[T any] struct{}\ntype Gone int\ntype Shape struct{}\n")
  write("receiver/methods.go", "package receiver\nfunc (w *Worker) Run() { println(1) }\nfunc (w Worker) Remove() {}\nfunc (t Tone) Sound() { println(1) }\nfunc (b *Box[T]) Get() { println(1) }\nfunc (g Gone) Vanish() {}\nfunc (s Shape) Old() {}\n")
  write("notes.txt", "before")
  write("empty.txt", "before")
  write("notes [text]\n.txt", "old")
  git("add", ".")
  git("commit", "-qm", "before")
  local base = git("rev-parse", "HEAD")
  write("sample.go", "package sample\n// After\nfunc Changed() { println(2) }\nfunc Added() {}")
  write("one/cache.go", "package cache\nfunc One() { println(2) }")
  write("two/cache.go", "package cache\nfunc Two() { println(2) }")
  write("sample_test.go", "package sample_test\nfunc Inspect() { println(2) }")
  write("imports/first.go", 'package imports\nimport (\n renamed "fmt"\n logger "log"\n)\n')
  write("imports/second.go", 'package imports\nimport other "fmt"\n')
  vim.fn.delete(repository .. "/gone/old.go")
  write("receiver/types.go", "package receiver\ntype Worker struct { Count string }\ntype Tone int\ntype Box[T any] struct{}\ntype Fresh int\ntype Shape int\n")
  write("receiver/methods.go", "package receiver\nfunc (w Worker) Run() { println(2) }\nfunc (w *Worker) Add() {}\nfunc (t *Tone) Sound() { println(2) }\nfunc (b *Box[T]) Get() { println(2) }\nfunc (f *Fresh) Start() {}\nfunc (s Shape) New() {}\n")
  write("notes.txt", "after")
  vim.fn.writefile({}, repository .. "/empty.txt")
  write("notes [text]\n.txt", "new")
  git("add", ".")
  git("commit", "-qm", "after")
  local head = git("rev-parse", "HEAD")

  local cli = vim.system({ binary, "-repo", repository, base, head }, { text = true }):wait()
  assert(cli.code == 0, cli.stderr)
  local document = vim.json.decode(cli.stdout)
  assert(document.base == base and document.head == head)
  local ordinary_diff = document.diff

  local notifications = {}
  vim.notify = function(message)
    notifications[#notifications + 1] = message
  end
  vim.cmd("cd " .. vim.fn.fnameescape(repository))
  vim.cmd("luafile " .. vim.fn.fnameescape(root .. "/review.lua"))
  vim.cmd("runtime plugin/semantic_review.lua")
  vim.cmd("SemanticReview " .. base .. " " .. head)
  assert(vim.wait(10000, function()
    return #vim.api.nvim_list_tabpages() == 2 or #notifications > 0
  end), "review did not open")
  assert(#notifications == 0, table.concat(notifications, "\n"))

  local list_window = vim.api.nvim_get_current_win()
  local list = vim.api.nvim_win_get_buf(list_window)
  local diff_window
  for _, window in ipairs(vim.api.nvim_tabpage_list_wins(0)) do
    if window ~= list_window then
      diff_window = window
    end
  end
  assert(diff_window, "missing diff window")
  local lines = vim.api.nvim_buf_get_lines(list, 0, -1, false)
  local function row(text, start)
    for i = start or 1, #lines do
      local line = lines[i]
      if line:find(text, 1, true) then
        return i
      end
    end
    error("missing review row: " .. text)
  end
  local package_row = row("sample (.):")
  assert(row("  added (1)", package_row) < row("  changed (1)", package_row))
  assert(row("  changed (1)", package_row) < row("  deleted (1)", package_row))
  assert(row("cache (one):") < row("cache (two):"), "same-named packages were conflated")
  assert(row("sample_test (.):") > package_row, "external test package is missing")
  assert(row("retired (gone):"), "deleted package is missing")
  assert(row("import fmt (imports/first.go) [old -> renamed]"), "first file alias change is missing")
  assert(row("import fmt (imports/second.go) [old -> other]"), "same import in a second file is missing")
  assert(row("import log (imports/first.go) [logger]"), "added import alias is missing")
  assert(not table.concat(lines, "\n"):find("file imports/first.go", 1, true), "import scaffolding created a redundant file row")
  assert(not table.concat(lines, "\n"):find("file sample.go", 1, true), "symbol changes have a redundant file entry")
  for _, entry in ipairs(document.entries) do
    if entry.kind == "file" and entry.name == "gone/old.go" then
      assert(entry.diff:find("-package retired", 1, true) and not entry.diff:find("func Old", 1, true),
        "deleted-file fallback repeats a symbol instead of its uncovered package clause")
    end
  end
  assert(row("other files:") > package_row, "unsupported files disappeared")
  assert(not table.concat(lines, "\n"):find("sample.go:3", 1, true), "low-level metadata dominates default labels")
  assert(row("file notes [text]\\n.txt"), "unusual filename is not visible")
  assert(lines[row("method Worker.Run")] == "      ~ method Worker.Run (changed)", "changed method is not nested")
  assert(lines[row("method Worker.Add")] == "      + method Worker.Add (added)", "added method lost its own status")
  assert(lines[row("method Worker.Remove")] == "      - method Worker.Remove (deleted)", "deleted method lost its own status")
  local worker = row("~ struct Worker")
  assert(worker < row("method Worker.Run") and row("method Worker.Run") < row("type Box (unchanged)"),
    "methods are separated from their changed receiver type")
  assert(row("type Tone (unchanged)") < row("method Tone.Sound"), "non-struct receiver context is missing")
  assert(row("type Box (unchanged)") < row("method Box.Get"), "generic pointer receiver context is missing")
  assert(row("+ type Fresh") < row("method Fresh.Start"), "added receiver lost its method")
  assert(row("- type Gone") < row("method Gone.Vanish"), "deleted receiver lost its method")
  assert(row("+ type Shape") < row("method Shape.New") and row("method Shape.New") < row("~ struct Worker"),
    "new method did not follow the new side of a receiver kind change")
  assert(row("- struct Shape") < row("method Shape.Old") and row("method Shape.Old") < row("type Box (unchanged)"),
    "deleted method did not follow the old side of a receiver kind change")
  local seen = {}
  local symbols = 0
  for _, line in ipairs(lines) do
    if line:match("^ +[+~%-] ") then
      symbols = symbols + 1
    end
    local name = line:match("method ([%w_.]+)")
    if name then
      assert(not seen[name], "method is duplicated: " .. name)
      seen[name] = true
    end
  end
  assert(symbols == #document.entries, "receiver nesting hid or duplicated changed entries: "
    .. symbols .. "/" .. #document.entries)

  local function action(key)
    vim.api.nvim_set_current_win(list_window)
    for _, mapping in ipairs(vim.api.nvim_buf_get_keymap(list, "n")) do
      if mapping.lhs == key then
        mapping.callback()
        return
      end
    end
    error("missing mapping: " .. key)
  end
  local function select(text)
    vim.api.nvim_set_current_win(list_window)
    vim.api.nvim_win_set_cursor(list_window, { row(text), 0 })
    action("<CR>")
  end
  local function preview()
    local buffer = vim.api.nvim_win_get_buf(diff_window)
    return table.concat(vim.api.nvim_buf_get_lines(buffer, 0, -1, false), "\n")
  end

  select("import fmt (imports/first.go)")
  assert(preview():find('-old "fmt"', 1, true) and preview():find('+renamed "fmt"', 1, true),
    "import alias patch is missing")
  assert(not preview():find('"log"', 1, true), "import patch includes adjacent import")
  action("o")
  assert(vim.fn.resolve(vim.api.nvim_buf_get_name(0)) == vim.fn.resolve(repository .. "/imports/first.go"),
    "import navigated to the wrong file")
  assert(vim.api.nvim_win_get_cursor(0)[1] == 3, "import navigated to the wrong line")

  select("~ struct Worker")
  assert(preview():find("+type Worker struct { Count string }", 1, true), "type diff was replaced by a method diff")
  select("method Worker.Run")
  assert(preview():find("+func (w Worker) Run()", 1, true), "method has lost its own patch")
  assert(not preview():find("Remove()", 1, true) and not preview():find("Add()", 1, true),
    "nested method patch includes adjacent methods")
  action("o")
  assert(vim.fn.resolve(vim.api.nvim_buf_get_name(0)) == vim.fn.resolve(repository .. "/receiver/methods.go"))
  assert(vim.api.nvim_win_get_cursor(0)[1] == 2, "method did not navigate to its own declaration")
  select("method Worker.Remove")
  action("o")
  assert(notifications[#notifications]:find("deleted entries", 1, true), "deleted nested method navigated to source")
  vim.api.nvim_set_current_win(list_window)
  vim.api.nvim_win_set_cursor(list_window, { row("type Box (unchanged)"), 0 })
  action("]c")
  assert(vim.api.nvim_win_get_cursor(list_window)[1] == row("method Box.Get"), "context heading was included in changed-symbol navigation")
  select("method Tone.Sound")
  action("o")
  assert(vim.api.nvim_win_get_cursor(0)[1] == 4, "non-struct pointer receiver navigation is incorrect")

  select("function Changed")
  assert(preview():find("-func Changed() { println(1) }", 1, true), "missing old symbol body")
  assert(preview():find("+func Changed() { println(2) }", 1, true), "missing new symbol body")
  assert(not preview():find("func Added", 1, true) and not preview():find("func Deleted", 1, true),
    "selected function diff still shows neighboring declarations")
  action("d")
  assert(preview() == ordinary_diff, "ordinary diff was not preserved")
  local diff_buffer = vim.api.nvim_win_get_buf(diff_window)
  action("<Tab>")
  assert(vim.api.nvim_get_current_win() == list_window, "toggle stole list focus")
  local source_buffer = vim.api.nvim_win_get_buf(diff_window)
  assert(vim.fn.resolve(vim.api.nvim_buf_get_name(source_buffer)) == vim.fn.resolve(repository .. "/sample.go"))
  vim.api.nvim_win_set_cursor(list_window, { row("function Added"), 0 })
  vim.api.nvim_exec_autocmds("CursorMoved", { buffer = list })
  assert(vim.api.nvim_win_get_buf(diff_window) == source_buffer, "source browsing created a substitute buffer")
  assert(vim.api.nvim_win_get_cursor(diff_window)[1] == 4, "source browsing did not follow selection")
  vim.api.nvim_win_set_cursor(list_window, { row("function Changed"), 0 })
  vim.api.nvim_exec_autocmds("CursorMoved", { buffer = list })
  action("<Tab>")
  assert(vim.api.nvim_win_get_buf(diff_window) == diff_buffer, "toggle did not return to the retained diff buffer")
  assert(preview():find("+func Changed()", 1, true))
  action("o")
  assert(vim.fn.resolve(vim.api.nvim_buf_get_name(0)) == vim.fn.resolve(repository .. "/sample.go"),
    "source navigation failed: " .. vim.api.nvim_buf_get_name(0) .. "\n" .. table.concat(notifications, "\n"))
  local cursor = vim.api.nvim_win_get_cursor(0)
  assert(cursor[1] == 3 and cursor[2] == 5, "navigation should land on the identifier, not the doc comment")

  local source = vim.api.nvim_get_current_buf()
  assert(source == source_buffer and vim.bo[source].buftype == "", "source is not the real file buffer")
  local source_window = vim.api.nvim_get_current_win()
  vim.cmd("SemanticReviewToggle")
  assert(vim.api.nvim_get_current_win() == source_window and vim.api.nvim_win_get_buf(source_window) == diff_buffer)
  vim.cmd("SemanticReviewToggle")
  assert(vim.api.nvim_get_current_win() == source_window and vim.api.nvim_win_get_buf(source_window) == source)
  action("gr")
  assert(notifications[#notifications]:find("references", 1, true), "missing LSP was not reported")

  local request, closing, sequence = nil, false, 0
  local client = vim.lsp.start({
    name = "review-reference-fixture",
    root_dir = repository,
    cmd = function(dispatchers)
      return {
        request = function(method, params, callback)
          sequence = sequence + 1
          vim.schedule(function()
            if method == "initialize" then
              callback(nil, { capabilities = { referencesProvider = true, textDocumentSync = 1 } })
              return
            end
            if method == "textDocument/references" then
              request = params
              callback(nil, {
                {
                  uri = vim.uri_from_fname(repository .. "/use.go"),
                  range = { start = { line = 1, character = 13 }, ["end"] = { line = 1, character = 20 } },
                },
              })
              return
            end
            callback(nil, nil)
          end)
          return true, sequence
        end,
        notify = function()
          return true
        end,
        is_closing = function()
          return closing
        end,
        terminate = function()
          closing = true
          dispatchers.on_exit(0, 0)
        end,
      }
    end,
  }, { bufnr = source })
  assert(client and vim.wait(5000, function()
    return vim.lsp.get_client_by_id(client).initialized
  end), "fixture LSP did not attach")
  action("gr")
  assert(vim.wait(5000, function()
    return request ~= nil and #vim.fn.getqflist() > 0
  end), "references did not reach the attached LSP and native quickfix list: "
    .. vim.inspect(request) .. "\n" .. table.concat(notifications, "\n"))
  assert(vim.fn.resolve(vim.uri_to_fname(request.textDocument.uri)) == vim.fn.resolve(repository .. "/sample.go"))
  assert(request.position.line == 2 and request.position.character == 5, "references requested at the wrong identifier")
  assert(request.context.includeDeclaration == false, "reference results should not include the declaration")
  local references = vim.fn.getqflist()
  assert(vim.fn.resolve(vim.api.nvim_buf_get_name(references[1].bufnr)) == vim.fn.resolve(repository .. "/use.go"))
  vim.lsp.get_client_by_id(client):stop(true)
  action("o")

  vim.api.nvim_buf_set_lines(source, 0, 0, false, { "// unsaved" })
  action("o")
  assert(notifications[#notifications]:find("unsaved edits", 1, true), "unsaved buffer was not guarded")
  action("gr")
  assert(notifications[#notifications]:find("unsaved edits", 1, true), "references bypassed the navigation guard")
  action("<Tab>")
  assert(vim.api.nvim_win_get_buf(diff_window) == diff_buffer, "could not leave an edited source buffer")
  action("<Tab>")
  assert(vim.api.nvim_win_get_buf(diff_window) == diff_buffer and vim.bo[source].modified,
    "toggle discarded edits or entered a stale source")
  vim.api.nvim_buf_set_lines(source, 0, 1, false, {})
  vim.bo[source].modified = false
  vim.api.nvim_buf_set_lines(source, 0, 0, false, { "// stale buffer" })
  vim.bo[source].modified = false
  action("o")
  assert(notifications[#notifications]:find("differs from", 1, true), "stale unmodified buffer was not guarded")
  vim.api.nvim_buf_set_lines(source, 0, 1, false, {})
  vim.bo[source].modified = false

  write("sample.go", "package sample\n// local edit")
  action("o")
  assert(notifications[#notifications]:find("local changes", 1, true), "dirty checkout was not guarded")
  git("restore", "--", "sample.go")
  -- Discard only the disposable fixture's working file, never the real checkout.
  git("checkout", "-q", base)
  action("o")
  assert(notifications[#notifications]:find("not the reviewed head", 1, true), "revision mismatch was not guarded")
  git("checkout", "-q", head)

  select("function Deleted")
  action("o")
  assert(notifications[#notifications]:find("deleted entries", 1, true), "deleted source should remain diff-only")
  select("file notes.txt")
  assert(preview():find("+after", 1, true), "unsupported file diff is missing")
  action("[c")
  assert(vim.api.nvim_win_get_cursor(list_window)[1] == row("file notes [text]\\n.txt"))
  action("]c")
  assert(vim.api.nvim_win_get_cursor(list_window)[1] == row("file notes.txt"))
  select("file empty.txt")
  action("<Tab>")
  action("<Tab>")
  action("<Tab>")
  assert(vim.fn.resolve(vim.api.nvim_buf_get_name(vim.api.nvim_win_get_buf(diff_window)))
    == vim.fn.resolve(repository .. "/empty.txt"), "empty files cannot be toggled back to source")
  action("q")
  assert(#vim.api.nvim_list_tabpages() == 1, "review tab did not close")

  local count = #notifications
  vim.cmd("SemanticReview missing-revision HEAD")
  assert(vim.wait(10000, function()
    return #notifications > count
  end), "CLI failure was not reported")
  assert(notifications[#notifications]:find("revision", 1, true), "CLI error detail was lost")
  assert(#vim.api.nvim_list_tabpages() == 1, "failed review opened a success-shaped tab")

  git("checkout", "-qb", "review-feature", head)
  write("feature.go", "package sample\nfunc Feature() {}")
  git("add", "feature.go")
  git("commit", "-qm", "feature")
  local feature = git("rev-parse", "HEAD")
  git("checkout", "-qb", "integration", head)
  write("upstream.go", "package sample\nfunc UpstreamOnly() {}")
  git("add", "upstream.go")
  git("commit", "-qm", "upstream")
  git("checkout", "-q", "review-feature")
  vim.cmd("SemanticReviewPR integration")
  assert(vim.wait(10000, function()
    return #vim.api.nvim_list_tabpages() == 2
  end), "merge-base review did not open")
  local pr_list = vim.api.nvim_get_current_buf()
  local pr_lines = table.concat(vim.api.nvim_buf_get_lines(pr_list, 0, -1, false), "\n")
  assert(pr_lines:find(head:sub(1, 8) .. " -> " .. feature:sub(1, 8), 1, true),
    "review did not compare the merge base to HEAD")
  assert(pr_lines:find("function Feature", 1, true) and not pr_lines:find("UpstreamOnly", 1, true),
    "merge-base review included upstream-only changes")
  vim.cmd("tabclose")
  for _, ref in ipairs({ "missing-branch", "--help" }) do
    local previous = #notifications
    vim.cmd("SemanticReviewPR " .. ref)
    assert(#notifications > previous and notifications[#notifications]:find("base ref", 1, true),
      "invalid ref was not reported safely")
  end
  git("checkout", "--orphan", "unrelated")
  git("rm", "-rf", ".")
  write("unrelated.txt", "unrelated history")
  git("add", ".")
  git("commit", "-qm", "unrelated")
  git("checkout", "-q", "review-feature")
  local previous = #notifications
  vim.cmd("SemanticReviewPR unrelated")
  assert(#notifications > previous and notifications[#notifications]:find("merge base", 1, true),
    "unrelated histories did not report merge-base failure")
  assert(#vim.api.nvim_list_tabpages() == 1, "merge-base failure opened a review")
end

local ok, err = xpcall(run, debug.traceback)
vim.cmd("cd " .. vim.fn.fnameescape(root))
vim.fn.delete(repository, "rf")
if not ok then
  io.stderr:write(err .. "\n")
  vim.cmd("cquit 1")
end
print("Neovim/CLI end-to-end review passed")
vim.cmd("qa!")
