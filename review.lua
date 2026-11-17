local file = debug.getinfo(1, "S").source:sub(2)
local root = vim.fn.fnamemodify(file, ":p:h")

vim.opt.runtimepath:append(root .. "/nvim")
require("semantic_review").setup({
  command = vim.env.SEMANTIC_REVIEW_BIN or root .. "/bin/semantic-review",
})
