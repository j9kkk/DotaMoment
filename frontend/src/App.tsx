import { useEffect } from 'react';
import { BrowserRouter, Navigate, Route, Routes, useLocation } from 'react-router-dom';
import { AuthModal } from './components/AuthModal';
import { ErrorBoundary } from './components/ErrorBoundary';
import { Navbar } from './components/Navbar';
import { AuthProvider } from './context/AuthContext';
import { loadCatalog } from './services/catalog';
import { Admin } from './pages/Admin';
import { Billing } from './pages/Billing';
import { Home } from './pages/Home';
import { Jobs } from './pages/Jobs';
import { Settings } from './pages/Settings';
import { Share } from './pages/Share';
import { Showcase } from './pages/Showcase';
import { Studio } from './pages/Studio';

function AppShell() {
  const location = useLocation();
  const isSharePage = location.pathname.startsWith('/share/');

  useEffect(() => {
    void loadCatalog();
  }, []);

  return (
    <>
      {!isSharePage && <Navbar />}
      <Routes>
        <Route path="/" element={<Home />} />
        <Route path="/studio" element={<Studio />} />
        <Route path="/showcase" element={<Showcase />} />
        <Route path="/jobs" element={<Jobs />} />
        <Route path="/billing" element={<Billing />} />
        <Route path="/settings" element={<Settings />} />
        <Route path="/admin" element={<Admin />} />
        <Route path="/share/:id" element={<Share />} />
        <Route path="*" element={<Navigate to="/" replace />} />
      </Routes>
      <AuthModal />
    </>
  );
}

export function App() {
  return (
    <ErrorBoundary>
      <AuthProvider>
        <BrowserRouter>
          <AppShell />
        </BrowserRouter>
      </AuthProvider>
    </ErrorBoundary>
  );
}

export default App;
