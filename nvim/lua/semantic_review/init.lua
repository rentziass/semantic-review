local M = {}
local options = { command = "semantic-review" }
local views = {}

local function notify(message)
  vim.notify("semantic-review: " .. message, vim.log.levels.ERROR)
end

local function label(text)
  return text:gsub("\\", "\\\\"):gsub("\n", "\\n"):gsub("\r", "\\r"):gsub("\t", "\\t")
end

local function scratch(name, filetype)
  local buffer = vim.api.nvim_create_buf(false, true)
  vim.api.nvim_buf_set_name(buffer, name)
  vim.bo[buffer].filetype = filetype
  vim.bo[buffer].bufhidden = "wipe"
  vim.bo[buffer].swapfile = false
  return buffer
end

local function write(buffer, text)
  vim.bo[buffer].modifiable = true
  vim.api.nvim_buf_set_lines(buffer, 0, -1, false, vim.split(text, "\n", { plain = true }))
  vim.bo[buffer].modifiable = false
end

local function git(repository, ...)
  return vim.system({ "git", "--literal-pathspecs", "-C", repository, ... }, { text = true }):wait()
end

local function receivers(package)
  local types, methods = {}, {}
  for _, change in ipairs({ "added", "changed", "deleted" }) do
    local nodes = {}
    for _, entry in ipairs(package[change]) do
      local receiver = entry.kind == "method" and entry.name:match("^([^.]+)%.")
      if receiver then
        methods[#methods + 1] = { receiver = receiver, entry = entry }
      else
        local node = { entry = entry, methods = {} }
        nodes[#nodes + 1] = node
        if entry.kind == "struct" or entry.kind == "interface" or entry.kind == "type" then
          types[entry.name] = types[entry.name] or {}
          table.insert(types[entry.name], node)
        end
      end
    end
    package[change] = nodes
  end
  local context = {}
  for _, method in ipairs(methods) do
    local candidates = {}
    for _, node in ipairs(types[method.receiver] or {}) do
      local side = method.entry.change == "deleted" and "before" or "after"
      if node.entry[side] then
        candidates[#candidates + 1] = node
      end
    end
    if #candidates == 1 then
      table.insert(candidates[1].methods, method.entry)
    else
      context[method.receiver] = context[method.receiver] or {
        name = method.receiver,
        ambiguous = types[method.receiver] ~= nil,
        methods = {},
      }
      table.insert(context[method.receiver].methods, method.entry)
    end
  end
  package.context = vim.tbl_values(context)
  table.sort(package.context, function(a, b)
    return a.name < b.name
  end)
end

local function packages(entries)
  local groups = {}
  for _, entry in ipairs(entries) do
    local package = entry.package
    local key = package and (package.directory .. "\0" .. package.name) or ""
    if not groups[key] then
      groups[key] = {
        name = package and package.name or "other files",
        directory = package and package.directory or "",
        unknown = not package,
        added = {}, changed = {}, deleted = {},
      }
    end
    table.insert(groups[key][entry.change], entry)
  end
  local ordered = vim.tbl_values(groups)
  table.sort(ordered, function(a, b)
    if a.unknown ~= b.unknown then
      return not a.unknown
    end
    if a.name ~= b.name then
      return a.name < b.name
    end
    return a.directory < b.directory
  end)
  for _, group in ipairs(ordered) do
    receivers(group)
    group.title = group.name
    if not group.unknown then
      group.title = group.name .. " (" .. group.directory .. ")"
    end
  end
  return ordered
end

local function show(result)
  vim.cmd("tabnew")
  local tab = vim.api.nvim_get_current_tabpage()
  local list_window = vim.api.nvim_get_current_win()
  local list = scratch("semantic-review://" .. list_window .. "/symbols", "semanticreview")
  vim.api.nvim_win_set_buf(list_window, list)
  vim.cmd("rightbelow vsplit")
  local diff_window = vim.api.nvim_get_current_win()
  local diff = scratch("semantic-review://" .. list_window .. "/diff", "diff")
  vim.bo[diff].bufhidden = "hide"
  vim.api.nvim_win_set_buf(diff_window, diff)
  vim.wo[diff_window].wrap = false
  vim.api.nvim_set_current_win(list_window)
  vim.api.nvim_win_set_width(list_window, math.max(26, math.min(48, math.floor(vim.o.columns * 0.38))))
  vim.wo[list_window].wrap = false
  vim.wo[list_window].cursorline = true
  vim.wo[list_window].number = false
  vim.wo[list_window].relativenumber = false
  vim.wo[list_window].signcolumn = "no"
  vim.wo[list_window].winbar = "%#Title#Semantic review%*"
  vim.wo[list_window].statusline = " " .. #result.entries .. " entries"

  local lines = {
    result.base:sub(1, 8) .. " -> " .. result.head:sub(1, 8),
    "Tab source/diff  gr refs",
    "Enter diff  d all  o open",
    "]c/[c move  gd def  q close",
    "",
  }
  local rows, selectable, highlights = {}, {}, {}
  local styles = { added = "DiagnosticOk", changed = "DiagnosticWarn", deleted = "DiagnosticError" }
  local markers = { added = "+", changed = "~", deleted = "-" }
  for i = 1, #lines - 1 do
    highlights[#highlights + 1] = { row = i, group = "Comment", start = 0 }
  end
  local function symbol(entry, indent, suffix)
    if entry.kind == "import" then
      local location = entry.after or entry.before
      suffix = " (" .. label(location.path) .. ")"
      if entry.change == "changed" and entry.import then
        local before, after = entry.import.before_alias, entry.import.after_alias
        if before ~= after then
          suffix = suffix .. " [" .. label(before == "" and "default" or before)
            .. " -> " .. label(after == "" and "default" or after) .. "]"
        end
      end
      if entry.change ~= "changed" and entry.import then
        local alias = entry.import.after_alias or entry.import.before_alias
        if alias and alias ~= "" then
          suffix = suffix .. " [" .. label(alias) .. "]"
        end
      end
    end
    lines[#lines + 1] = string.rep(" ", indent) .. markers[entry.change] .. " "
      .. entry.kind .. " " .. label(entry.name) .. (suffix or "")
    rows[#lines] = entry
    selectable[#selectable + 1] = #lines
    highlights[#highlights + 1] = { row = #lines, group = styles[entry.change], start = indent, finish = indent + 1 }
  end
  local function methods(node)
    table.sort(node.methods, function(a, b)
      if a.name ~= b.name then
        return a.name < b.name
      end
      return a.change < b.change
    end)
    for _, entry in ipairs(node.methods) do
      symbol(entry, 6, " (" .. entry.change .. ")")
    end
  end
  for _, package in ipairs(packages(result.entries)) do
    lines[#lines + 1] = label(package.title) .. ":"
    highlights[#highlights + 1] = { row = #lines, group = "Title", start = 0 }
    for _, change in ipairs({ "added", "changed", "deleted" }) do
      local entries = package[change]
      if #entries > 0 then
        lines[#lines + 1] = "  " .. change .. " (" .. #entries .. ")"
        highlights[#highlights + 1] = { row = #lines, group = styles[change], start = 2 }
        for _, node in ipairs(entries) do
          symbol(node.entry, 4)
          methods(node)
        end
      end
    end
    if #package.context > 0 then
      lines[#lines + 1] = "  receiver types"
      highlights[#highlights + 1] = { row = #lines, group = "Directory", start = 2 }
    end
    for _, node in ipairs(package.context) do
      lines[#lines + 1] = "    type " .. label(node.name) .. (node.ambiguous and " (receiver)" or " (unchanged)")
      highlights[#highlights + 1] = { row = #lines, group = "Comment", start = 4 }
      methods(node)
    end
    lines[#lines + 1] = ""
  end
  if #selectable == 0 then
    lines[#lines + 1] = "No changes between revisions"
    lines[#lines + 1] = "d opens the ordinary diff"
  end
  write(list, table.concat(lines, "\n"))
  local namespace = vim.api.nvim_create_namespace("semantic_review")
  for _, highlight in ipairs(highlights) do
    vim.api.nvim_buf_set_extmark(list, namespace, highlight.row - 1, highlight.start, {
      end_col = highlight.finish or #lines[highlight.row],
      hl_group = highlight.group,
    })
  end

  local mode, current_entry = "diff", nil
  local function selected()
    return rows[vim.api.nvim_win_get_cursor(list_window)[1]] or current_entry
  end

  local function title(view, entry)
    local text = view
    if entry then
      text = text .. " / " .. entry.kind .. " " .. label(entry.name)
    end
    vim.wo[diff_window].winbar = "%#Title#" .. text:gsub("%%", "%%%%") .. "%*"
    vim.wo[diff_window].statusline = " " .. view .. "  |  :SemanticReviewToggle"
  end

  local function preview(text, entry)
    if not vim.api.nvim_win_is_valid(diff_window) then
      notify("diff window was closed; reopen the review")
      return
    end
    vim.api.nvim_win_set_buf(diff_window, diff)
    write(diff, text)
    vim.api.nvim_win_set_cursor(diff_window, { 1, 0 })
    title(entry and "Diff" or "Ordinary diff", entry)
  end

  local function entry_diff()
    local entry = selected()
    if entry then
      current_entry = entry
      mode = "diff"
      local text = entry.diff
      if entry.reason then
        text = "# " .. entry.reason .. "\n\n" .. text
      end
      preview(text, entry)
    end
  end

  local function source()
    local entry = selected()
    if not entry then
      return false
    end
    if not entry.after then
      notify("deleted entries have no checked-out location; inspect their diff")
      return false
    end
    local current = git(result.repository, "rev-parse", "--verify", "HEAD")
    if current.code ~= 0 then
      notify(current.stderr)
      return false
    end
    if vim.trim(current.stdout) ~= result.head then
      notify("checkout is not the reviewed head revision")
      return false
    end
    local path = result.repository .. "/" .. entry.after.path
    local buffer = vim.fn.bufnr(path)
    if buffer ~= -1 and vim.bo[buffer].modified then
      notify("source buffer has unsaved edits; line numbers may be stale")
      return false
    end
    local clean = git(result.repository, "diff", "--no-ext-diff", "--no-textconv", "--quiet", result.head, "--", entry.after.path)
    if clean.code ~= 0 then
      notify(clean.code == 1 and "source has local changes; line numbers may be stale" or clean.stderr)
      return false
    end
    if vim.fn.filereadable(path) == 0 then
      notify("checked-out path is not a readable file; inspect its diff")
      return false
    end
    if buffer ~= -1 and vim.api.nvim_buf_is_loaded(buffer) then
      local disk = vim.fn.readfile(path)
      if #disk == 0 then
        disk = { "" }
      end
      if not vim.deep_equal(vim.api.nvim_buf_get_lines(buffer, 0, -1, false), disk) then
        notify("source buffer differs from the checked-out file; reload it before navigating")
        return false
      end
    end
    if not vim.api.nvim_win_is_valid(diff_window) then
      notify("source window was closed; reopen the review")
      return false
    end
    vim.api.nvim_win_call(diff_window, function()
      if buffer ~= -1 and vim.api.nvim_buf_is_loaded(buffer) then
        vim.api.nvim_win_set_buf(diff_window, buffer)
      else
        vim.api.nvim_cmd({ cmd = "edit", args = { path } }, {})
      end
      local line = math.max(entry.after.name_line or entry.after.start_line, 1)
      local column = math.max((entry.after.name_column or 1) - 1, 0)
      vim.api.nvim_win_set_cursor(diff_window, { line, column })
    end)
    mode = "source"
    title("Source", entry)
    return true
  end

  local function open_source()
    if source() then
      vim.api.nvim_set_current_win(diff_window)
      return true
    end
    return false
  end

  local function lsp(action)
    if not open_source() then
      return
    end
    local method = action == "references" and "textDocument/references" or "textDocument/definition"
    if #vim.lsp.get_clients({ bufnr = vim.api.nvim_get_current_buf(), method = method }) == 0 then
      notify("no LSP client supporting " .. action .. " is attached to this source buffer")
      return
    end
    if action == "references" then
      vim.lsp.buf.references({ includeDeclaration = false })
      return
    end
    vim.lsp.buf.definition()
  end

  local function toggle()
    if mode == "source" then
      entry_diff()
      return
    end
    source()
  end
  views[tab] = toggle

  local function update_selection()
    local entry = rows[vim.api.nvim_win_get_cursor(list_window)[1]]
    if not entry then
      return
    end
    current_entry = entry
    if mode == "source" and entry.after then
      if source() then
        return
      end
    end
    entry_diff()
  end

  local function next_entry(direction)
    local current = vim.api.nvim_win_get_cursor(list_window)[1]
    if direction == 1 then
      for _, row in ipairs(selectable) do
        if row > current then
          vim.api.nvim_win_set_cursor(list_window, { row, 0 })
          update_selection()
          return
        end
      end
    end
    if direction == -1 then
      for i = #selectable, 1, -1 do
        if selectable[i] < current then
          vim.api.nvim_win_set_cursor(list_window, { selectable[i], 0 })
          update_selection()
          return
        end
      end
    end
  end

  local function map(key, callback, buffer)
    vim.keymap.set("n", key, callback, { buffer = buffer or list, silent = true })
  end
  map("<CR>", entry_diff)
  map("d", function()
    mode = "diff"
    preview(result.diff)
  end)
  map("<Tab>", toggle)
  map("<Tab>", toggle, diff)
  map("o", open_source)
  map("gd", function()
    lsp("definition")
  end)
  map("gr", function()
    lsp("references")
  end)
  map("]c", function()
    next_entry(1)
  end)
  map("[c", function()
    next_entry(-1)
  end)
  map("q", function()
    vim.cmd("tabclose")
  end)
  vim.api.nvim_create_autocmd("CursorMoved", { buffer = list, callback = update_selection })
  vim.api.nvim_create_autocmd("BufWipeout", {
    buffer = list,
    once = true,
    callback = function()
      views[tab] = nil
      if vim.api.nvim_buf_is_valid(diff) then
        vim.api.nvim_buf_delete(diff, { force = true })
      end
    end,
  })
  if selectable[1] then
    vim.api.nvim_win_set_cursor(list_window, { selectable[1], 0 })
    update_selection()
  else
    preview(result.diff)
  end
end

-- Compare committed revisions from the current editor working directory.
function M.open(base, head)
  if vim.fn.has("nvim-0.10") == 0 then
    notify("Neovim 0.10 or newer is required")
    return
  end
  local cwd = vim.fn.getcwd()
  local ok, err = pcall(function()
    vim.system({ options.command, "-repo", cwd, base, head }, { text = true }, function(process)
      vim.schedule(function()
        if process.code ~= 0 then
          notify(vim.trim(process.stderr))
          return
        end
        local decoded, result = pcall(vim.json.decode, process.stdout)
        if not decoded or type(result) ~= "table" or result.schema_version ~= 1
          or type(result.entries) ~= "table" or type(result.diff) ~= "string"
          or type(result.base) ~= "string" or type(result.head) ~= "string"
          or type(result.repository) ~= "string" then
          notify("CLI returned an invalid or unsupported review document")
          return
        end
        show(result)
      end)
    end)
  end)
  if not ok then
    notify(tostring(err))
  end
end

function M.setup(config)
  options.command = (config or {}).command or options.command
  vim.api.nvim_create_user_command("SemanticReviewPR", function(command)
    if #command.fargs ~= 1 then
      notify("usage: :SemanticReviewPR BASE_REF")
      return
    end
    local cwd = vim.fn.getcwd()
    local base = git(cwd, "rev-parse", "--verify", "--end-of-options", command.fargs[1] .. "^{commit}")
    if base.code ~= 0 then
      notify("cannot resolve base ref: " .. vim.trim(base.stderr))
      return
    end
    local head = git(cwd, "rev-parse", "--verify", "HEAD^{commit}")
    if head.code ~= 0 then
      notify("cannot resolve HEAD: " .. vim.trim(head.stderr))
      return
    end
    local merge = git(cwd, "merge-base", "--all", vim.trim(base.stdout), vim.trim(head.stdout))
    if merge.code ~= 0 or vim.trim(merge.stdout) == "" then
      local detail = vim.trim(merge.stderr)
      notify("cannot find merge base" .. (detail ~= "" and ": " .. detail or "; histories may be unrelated"))
      return
    end
    local ancestors = vim.split(vim.trim(merge.stdout), "\n", { plain = true })
    if #ancestors ~= 1 then
      notify("multiple merge bases; choose explicit revisions with :SemanticReview BASE HEAD")
      return
    end
    M.open(ancestors[1], vim.trim(head.stdout))
  end, { nargs = "*", desc = "Review HEAD against the merge base with an explicit base ref", force = true })
  vim.api.nvim_create_user_command("SemanticReview", function(command)
    if #command.fargs ~= 2 then
      notify("usage: :SemanticReview BASE HEAD")
      return
    end
    M.open(command.fargs[1], command.fargs[2])
  end, { nargs = "+", desc = "Review Git revisions by changed Go symbols", force = true })
  vim.api.nvim_create_user_command("SemanticReviewToggle", function()
    local toggle = views[vim.api.nvim_get_current_tabpage()]
    if not toggle then
      notify("the current tab is not a review")
      return
    end
    toggle()
  end, { desc = "Toggle the review pane between diff and source", force = true })
end

return M
