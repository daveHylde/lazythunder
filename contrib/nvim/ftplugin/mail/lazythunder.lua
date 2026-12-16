-- Address completion in lazythunder drafts: on a To:, Cc: or Bcc: line the
-- addresses matching what you type pop up (from `lazythunder contacts`).
-- <C-n>/<C-p> pick, <C-y> or <CR> takes one; <C-x><C-u> asks again.
-- <localleader>i (or :LazythunderPasteImage) attaches the clipboard's image.
-- Install: copy to ~/.config/nvim/ftplugin/mail/ (drafts open as filetype mail).
if not vim.api.nvim_buf_get_name(0):match("lazythunder%-[^/]*%.eml$") then
  return
end

local separator = "--- write below this line ---"

-- in_header reports whether the cursor is on a recipient line above the separator.
local function in_header()
  local lnum = vim.fn.line(".")
  for _, l in ipairs(vim.api.nvim_buf_get_lines(0, 0, lnum - 1, false)) do
    if vim.startswith(l, separator) then
      return false
    end
  end
  local l = vim.api.nvim_get_current_line():lower()
  return l:match("^%s*to:") ~= nil or l:match("^%s*b?cc:") ~= nil
end

-- typed is the address being written: the text after the last ':' or ','.
local function typed()
  local before = vim.api.nvim_get_current_line():sub(1, vim.fn.col(".") - 1)
  local word = before:match("[^:,]*$")
  local lead = #word:match("^%s*")
  return word:sub(lead + 1), #before - #word + lead
end

function _G.lazythunder_complete(findstart, base)
  if findstart == 1 then
    if not in_header() then
      return -3 -- cancel quietly
    end
    local _, start = typed()
    return start
  end
  local out = vim.fn.systemlist({ "lazythunder", "contacts", base })
  if vim.v.shell_error ~= 0 then
    return {}
  end
  local items = {}
  for _, addr in ipairs(out) do
    -- equal: the list is already matched; Vim's prefix filter would drop "Kari <k@x>" for "k@x"
    items[#items + 1] = { word = addr, equal = 1 }
  end
  return { words = items, refresh = "always" } -- asked again per key while the menu is open
end

vim.bo.completefunc = "v:lua.lazythunder_complete"
vim.opt_local.completeopt = { "menuone", "noinsert" }

local group = vim.api.nvim_create_augroup("lazythunder_contacts_" .. vim.api.nvim_get_current_buf(), {})

-- Open the menu as you type; once open, refresh keeps it narrowing.
vim.api.nvim_create_autocmd("TextChangedI", {
  group = group,
  buffer = 0,
  callback = function()
    local word = typed()
    if not in_header() or word == "" or word:find(">", 1, true) then
      return -- a finished "Name <addr>" needs no list
    end
    vim.api.nvim_feedkeys(vim.keycode("<C-x><C-u>"), "n", false)
  end,
})

-- Keep nvim-cmp and blink.cmp off recipient lines, where this list shows instead.
vim.api.nvim_create_autocmd({ "InsertEnter", "CursorMovedI" }, {
  group = group,
  buffer = 0,
  callback = function()
    vim.b.completion = not in_header() -- blink.cmp
    if package.loaded.cmp and not vim.b.lazythunder_cmp then
      vim.b.lazythunder_cmp = true
      require("cmp").setup.buffer({ enabled = function() return not in_header() end })
    end
  end,
})

-- clipboard_image saves the clipboard's image to a file and returns its path
-- (wl-paste on Wayland, else xclip); nil and a reason when there is none.
local function clipboard_image()
  local list, get = { "wl-paste", "--list-types" }, function(t) return { "wl-paste", "--no-newline", "--type", t } end
  if vim.fn.executable("wl-paste") == 0 then
    list, get = { "xclip", "-selection", "clipboard", "-t", "TARGETS", "-o" },
      function(t) return { "xclip", "-selection", "clipboard", "-t", t, "-o" } end
  end
  local typ
  for _, t in ipairs(vim.fn.systemlist(list)) do
    if t:match("^image/%w+$") then
      typ = t
      break
    end
  end
  if not typ then
    return nil, "no image in the clipboard"
  end
  local data = vim.system(get(typ)):wait().stdout
  if not data or data == "" then
    return nil, "could not read the clipboard image"
  end
  local ext = typ:match("^image/(%w+)"):gsub("jpeg", "jpg")
  local path = string.format("%s/lazythunder-image-%s-%d.%s", vim.env.TMPDIR or "/tmp", os.date("%Y%m%d-%H%M%S"), vim.uv.hrtime() % 1000000, ext)
  local f = assert(io.open(path, "wb"))
  f:write(data)
  f:close()
  return path
end

-- Attach the clipboard's image: its file goes on the Attach: line.
local function paste_image()
  local path, err = clipboard_image()
  if not path then
    vim.notify(err, vim.log.levels.WARN)
    return
  end
  for i, l in ipairs(vim.api.nvim_buf_get_lines(0, 0, -1, false)) do
    local files = l:match("^%s*[Aa]ttach:%s*(.-)%s*$")
    if files then
      vim.api.nvim_buf_set_lines(0, i - 1, i, false, { "Attach: " .. (files == "" and path or files .. ", " .. path) })
      break
    end
    if vim.startswith(l, separator) then
      vim.api.nvim_buf_set_lines(0, i - 1, i - 1, false, { "Attach: " .. path })
      break
    end
  end
  vim.notify("attached " .. path)
end

vim.api.nvim_buf_create_user_command(0, "LazythunderPasteImage", paste_image, { desc = "Attach the clipboard's image" })
vim.keymap.set("n", "<localleader>i", paste_image, { buffer = 0, desc = "Attach the clipboard's image" })
