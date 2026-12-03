import { listen } from './save.js';
import { startSidebar } from './sidebar.js';
import { startBoard } from './store.js';

startSidebar();
startBoard();
listen();
