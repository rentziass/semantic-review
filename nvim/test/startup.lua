local root = vim.fn.getcwd()
local temporary = vim.fn.tempname()
vim.fn.mkdir(temporary .. "/state/nvim", "p")
vim.fn.mkdir(temporary .. "/config/nvim", "p")
local environment = {
  XDG_STATE_HOME = temporary .. "/state",
  XDG_CONFIG_HOME = temporary .. "/config",
  XDG_DATA_HOME = temporary .. "/data",
  XDG_CACHE_HOME = temporary .. "/cache",
  VIMINIT = "",
  EXINIT = "",
}
local init = temporary .. "/config/nvim/init.lua"
local config = root .. "/.nvim.lua"

local function launch(arguments)
  local command = { vim.v.progpath, "--headless", "-i", "NONE" }
  vim.list_extend(command, arguments)
  local result = vim.system(command, {
    cwd = root,
    env = environment,
    text = true,
    timeout = 10000,
  }):wait()
  assert(result.code == 0 and result.stderr == "", result.stderr .. result.stdout)
end

local function trust(action)
  launch({
    "-u", "NONE",
    "-c", "lua assert(vim.secure.trust({ action = " .. string.format("%q", action)
      .. ", path = " .. string.format("%q", config) .. " }))",
    "-c", "qa!",
  })
end

local function startup(exrc, expected)
  vim.fn.writefile({ "vim.o.exrc = " .. tostring(exrc) }, init)
  launch({
    "-c", "lua assert(vim.fn.exists(':SemanticReview') == " .. expected
      .. ", 'project view was not loaded as expected')",
    "-c", "qa!",
  })
end

local ok, err = xpcall(function()
  trust("deny")
  startup(true, 0)
  trust("allow")
  startup(false, 0)
  startup(true, 2)
end, debug.traceback)
vim.fn.delete(temporary, "rf")
if not ok then
  io.stderr:write(err .. "\n")
  vim.cmd("cquit 1")
end
print("Neovim project startup and trust checks passed")
vim.cmd("qa!")
